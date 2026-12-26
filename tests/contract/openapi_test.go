package contract

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return root
}

func loadOpenAPI(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile(filepath.Join(repoRoot(t), "contracts", "openapi", "nexo.yaml"))
	if err != nil {
		t.Fatalf("load openapi contract: %v", err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		t.Fatalf("validate openapi contract: %v", err)
	}
	return doc
}

type route struct {
	method string
	path   string
}

func registeredRoutes(t *testing.T, root string) map[route]bool {
	t.Helper()
	routes := map[route]bool{}
	fset := token.NewFileSet()

	addFile := func(path string, prefix string) {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			method := routeMethod(sel.Sel.Name)
			if method == "" || len(call.Args) == 0 {
				return true
			}
			if !isRouter(sel.X) {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			value, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatalf("unquote route in %s: %v", path, err)
			}
			routes[route{method: method, path: prefix + value}] = true
			return true
		})
	}

	cmdAPI := filepath.Join(root, "cmd", "api")
	entries, err := os.ReadDir(cmdAPI)
	if err != nil {
		t.Fatalf("read cmd/api: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		addFile(filepath.Join(cmdAPI, entry.Name()), "")
	}

	internal := filepath.Join(root, "internal")
	err = filepath.WalkDir(internal, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		normalized := filepath.ToSlash(path)
		if !strings.Contains(normalized, "/adapters/http/") {
			return nil
		}
		prefix := "/v1"
		if strings.HasSuffix(normalized, "/adapters/http/dev_tokens.go") {
			prefix = ""
		}
		addFile(path, prefix)
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal adapters: %v", err)
	}
	return routes
}

func routeMethod(name string) string {
	switch name {
	case "Get":
		return http.MethodGet
	case "Post":
		return http.MethodPost
	case "Put":
		return http.MethodPut
	case "Patch":
		return http.MethodPatch
	case "Delete":
		return http.MethodDelete
	default:
		return ""
	}
}

func isRouter(expr ast.Expr) bool {
	switch value := expr.(type) {
	case *ast.Ident:
		return value.Name == "r"
	case *ast.CallExpr:
		sel, ok := value.Fun.(*ast.SelectorExpr)
		return ok && sel.Sel.Name == "With" && isRouter(sel.X)
	default:
		return false
	}
}

func documentedRoutes(doc *openapi3.T) map[route]bool {
	routes := map[route]bool{}
	for path, item := range doc.Paths.Map() {
		operations := map[string]*openapi3.Operation{
			http.MethodGet:    item.Get,
			http.MethodPost:   item.Post,
			http.MethodPut:    item.Put,
			http.MethodPatch:  item.Patch,
			http.MethodDelete: item.Delete,
		}
		for method, op := range operations {
			if op != nil {
				routes[route{method: method, path: path}] = true
			}
		}
	}
	return routes
}

func TestOpenAPIValidatesAndCoversEveryRoute(t *testing.T) {
	doc := loadOpenAPI(t)
	registered := registeredRoutes(t, repoRoot(t))
	documented := documentedRoutes(doc)

	var missing []string
	for r := range registered {
		if !documented[r] {
			missing = append(missing, r.method+" "+r.path)
		}
	}
	var extra []string
	for r := range documented {
		if !registered[r] {
			extra = append(extra, r.method+" "+r.path)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Fatalf("routes registered in code but missing from OpenAPI: %v", missing)
	}
	if len(extra) > 0 {
		t.Fatalf("routes documented in OpenAPI but not registered in code: %v", extra)
	}
}

func TestOpenAPIIdempotencyErrorsAndAcceptedResponses(t *testing.T) {
	doc := loadOpenAPI(t)

	idempotentOperations := map[string]bool{
		"createPayment":    true,
		"authorizePayment": true,
		"refundPayment":    true,
	}
	acceptedOperations := map[string]bool{
		"authorizePayment":       true,
		"capturePayment":         true,
		"cancelPayment":          true,
		"refundPayment":          true,
		"startReconciliationRun": true,
		"replayWebhookDelivery":  true,
	}
	seenIdempotent := map[string]bool{}
	seenAccepted := map[string]bool{}

	for path, item := range doc.Paths.Map() {
		for method, op := range map[string]*openapi3.Operation{
			http.MethodGet:    item.Get,
			http.MethodPost:   item.Post,
			http.MethodPut:    item.Put,
			http.MethodPatch:  item.Patch,
			http.MethodDelete: item.Delete,
		} {
			if op == nil {
				continue
			}
			if op.OperationID == "" {
				t.Errorf("%s %s has no operationId", method, path)
				continue
			}
			if len(op.Responses.Map()) == 0 {
				t.Errorf("%s %s has no responses", method, path)
			}
			if strings.HasPrefix(path, "/v1/") && (op.Security == nil || len(*op.Security) == 0) {
				t.Errorf("%s %s must declare authentication security", method, path)
			}

			if idempotentOperations[op.OperationID] {
				seenIdempotent[op.OperationID] = true
				if !hasRequiredIdempotencyKey(op) {
					t.Errorf("%s %s must require the Idempotency-Key header", method, path)
				}
			}
			if acceptedOperations[op.OperationID] {
				seenAccepted[op.OperationID] = true
				if op.Responses.Value("202") == nil {
					t.Errorf("%s %s must document a 202 response", method, path)
				}
			}

			for code, responseRef := range op.Responses.Map() {
				if responseRef == nil || responseRef.Value == nil {
					t.Errorf("%s %s response %s is unresolved", method, path, code)
					continue
				}
				if code == "429" {
					if responseRef.Value.Headers["Retry-After"] == nil {
						t.Errorf("%s %s 429 response must document Retry-After", method, path)
					}
				}
				for contentType, mediaType := range responseRef.Value.Content {
					if mediaType == nil || mediaType.Schema == nil {
						continue
					}
					if contentType == "application/problem+json" && mediaType.Schema.Value == nil {
						t.Errorf("%s %s response %s has unresolved problem schema", method, path, code)
					}
				}
			}
		}
	}

	for name := range idempotentOperations {
		if !seenIdempotent[name] {
			t.Errorf("operation %s was not found in OpenAPI", name)
		}
	}
	for name := range acceptedOperations {
		if !seenAccepted[name] {
			t.Errorf("operation %s was not found in OpenAPI", name)
		}
	}
}

func hasRequiredIdempotencyKey(op *openapi3.Operation) bool {
	for _, paramRef := range op.Parameters {
		if paramRef == nil || paramRef.Value == nil {
			continue
		}
		if paramRef.Ref == "#/components/parameters/IdempotencyKey" {
			return paramRef.Value.Required
		}
		if paramRef.Value.In == "header" && paramRef.Value.Name == "Idempotency-Key" && paramRef.Value.Required {
			return true
		}
	}
	return false
}

func TestOpenAPIProblemResponseUsesRFC9457ContentType(t *testing.T) {
	doc := loadOpenAPI(t)
	problem := doc.Components.Responses["Problem"]
	if problem == nil || problem.Value == nil {
		t.Fatal("components.responses.Problem is missing")
	}
	if problem.Value.Content.Get("application/problem+json") == nil {
		t.Fatal("Problem response must use application/problem+json")
	}
	tooMany := doc.Components.Responses["TooManyRequests"]
	if tooMany == nil || tooMany.Value == nil {
		t.Fatal("components.responses.TooManyRequests is missing")
	}
	if tooMany.Value.Content.Get("application/problem+json") == nil {
		t.Fatal("TooManyRequests response must use application/problem+json")
	}
	if tooMany.Value.Headers["Retry-After"] == nil {
		t.Fatal("TooManyRequests response must document Retry-After")
	}
}

func TestOpenAPISchemasValidateRepresentativePayloads(t *testing.T) {
	doc := loadOpenAPI(t)

	paymentSchema := doc.Components.Schemas["Payment"]
	if paymentSchema == nil || paymentSchema.Value == nil {
		t.Fatal("components.schemas.Payment is missing")
	}
	validPayment := map[string]any{
		"id":              "pay_01",
		"merchant_id":     "mer_01",
		"amount":          map[string]any{"minor_units": 2500, "currency": "EUR"},
		"status":          "CREATED",
		"captured_amount": map[string]any{"minor_units": 0, "currency": "EUR"},
		"refunded_amount": map[string]any{"minor_units": 0, "currency": "EUR"},
		"reference":       "order-1",
		"version":         1,
		"created_at":      "2026-12-26T10:00:00Z",
		"updated_at":      "2026-12-26T10:00:00Z",
	}
	if err := paymentSchema.Value.VisitJSON(validPayment); err != nil {
		t.Fatalf("valid Payment payload rejected: %v", err)
	}
	invalidPayment := map[string]any{
		"id":              "pay_01",
		"merchant_id":     "mer_01",
		"amount":          map[string]any{"minor_units": 2500.5, "currency": "EUR"},
		"status":          "CREATED",
		"captured_amount": map[string]any{"minor_units": 0, "currency": "EUR"},
		"refunded_amount": map[string]any{"minor_units": 0, "currency": "EUR"},
		"reference":       "order-1",
		"version":         1,
		"created_at":      "2026-12-26T10:00:00Z",
		"updated_at":      "2026-12-26T10:00:00Z",
	}
	if err := paymentSchema.Value.VisitJSON(invalidPayment); err == nil {
		t.Fatal("invalid Payment payload with fractional minor_units was accepted")
	}

	problemSchema := doc.Components.Schemas["Problem"]
	if problemSchema == nil || problemSchema.Value == nil {
		t.Fatal("components.schemas.Problem is missing")
	}
	validProblem := map[string]any{
		"type":   "https://nexo.dev/problems/validation-error",
		"title":  "Validation failed",
		"status": 422,
		"detail": "amount must be positive",
		"code":   "VALIDATION_ERROR",
	}
	if err := problemSchema.Value.VisitJSON(validProblem); err != nil {
		t.Fatalf("valid Problem payload rejected: %v", err)
	}
	invalidProblem := map[string]any{
		"title":  "Validation failed",
		"status": 422,
	}
	if err := problemSchema.Value.VisitJSON(invalidProblem); err == nil {
		t.Fatal("Problem payload without type and code was accepted")
	}

	timelineSchema := doc.Components.Schemas["PaymentTimeline"]
	if timelineSchema == nil || timelineSchema.Value == nil {
		t.Fatal("components.schemas.PaymentTimeline is missing")
	}
	validTimeline := map[string]any{
		"transitions": []any{map[string]any{
			"id": "his_01", "payment_id": "pay_01", "from_status": "CREATED",
			"to_status": "UNKNOWN", "reason": "authorization_unknown",
			"occurred_at": "2026-12-26T10:00:00Z",
		}},
		"attempts": []any{},
		"provider_operations": []any{map[string]any{
			"id": "pop_01", "payment_id": "pay_01", "attempt_id": "att_01",
			"provider_id": "alpha-pay", "type": "AUTHORIZE", "state": "UNKNOWN",
			"started_at": "2026-12-26T10:00:00Z",
		}},
		"ledger_entries":     []any{},
		"webhook_deliveries": []any{},
	}
	if err := timelineSchema.Value.VisitJSON(validTimeline); err != nil {
		t.Fatalf("valid PaymentTimeline payload rejected: %v", err)
	}
	invalidTimeline := map[string]any{
		"transitions": []any{},
		"attempts":    []any{},
	}
	if err := timelineSchema.Value.VisitJSON(invalidTimeline); err == nil {
		t.Fatal("PaymentTimeline without provider_operations, ledger_entries and webhook_deliveries was accepted")
	}

	paymentsPageSchema := doc.Components.Schemas["PaymentsPage"]
	if paymentsPageSchema == nil || paymentsPageSchema.Value == nil {
		t.Fatal("components.schemas.PaymentsPage is missing")
	}
	if err := paymentsPageSchema.Value.VisitJSON(map[string]any{"data": []any{validPayment}}); err != nil {
		t.Fatalf("valid PaymentsPage payload rejected: %v", err)
	}
}
