package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTypeScriptSDKAgainstSandbox(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Fatalf("npm is required to run the TypeScript SDK tests: %v", err)
	}

	tenantID := uniqueTenantID(t)
	api := startAPI(t, tenantID)
	merchantID := seedTenant(t, tenantID)

	rateLimited := startAPI(t, tenantID,
		"NEXO_RATE_LIMIT_REQUESTS=1",
		"NEXO_RATE_LIMIT_WINDOW_MS=60000",
	)

	root, err := repoRoot()
	if err != nil {
		t.Fatalf("resolve repository root: %v", err)
	}
	sdkDir := filepath.Join(root, "sdk", "typescript")
	if _, err := os.Stat(filepath.Join(sdkDir, "node_modules")); err != nil {
		t.Fatalf("sdk/typescript/node_modules is missing; run npm ci --prefix sdk/typescript: %v", err)
	}

	cmd := exec.Command("npm", "run", "test:sandbox")
	cmd.Dir = sdkDir
	cmd.Env = append(os.Environ(),
		"NEXO_SDK_SANDBOX=1",
		"NEXO_SDK_BASE_URL="+api.baseURL,
		"NEXO_SDK_ACCESS_TOKEN="+api.token,
		"NEXO_SDK_MERCHANT_ID="+merchantID,
		"NEXO_SDK_RATE_LIMIT_BASE_URL="+rateLimited.baseURL,
		"NEXO_SDK_RATE_LIMIT_ACCESS_TOKEN="+rateLimited.token,
	)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("TypeScript SDK sandbox tests failed: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "# fail 0") {
		t.Fatalf("TypeScript SDK tests did not report zero failures:\n%s", output)
	}
	if strings.Contains(string(output), "# SKIP") {
		t.Fatalf("TypeScript SDK sandbox tests were skipped:\n%s", output)
	}
}
