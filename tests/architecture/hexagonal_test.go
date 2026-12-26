package architecture_test

import (
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePath = "github.com/ricardober93/nexo/"

// TestHexagonalDependencyRule enforces that domain and application packages
// never depend on adapters, transport, persistence or messaging technology.
func TestHexagonalDependencyRule(t *testing.T) {
	root := repoRoot(t)
	internal := filepath.Join(root, "internal")
	fset := token.NewFileSet()
	checked := map[string]int{"domain": 0, "application": 0}

	err := filepath.WalkDir(internal, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(internal, path)
		if err != nil {
			return err
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) != 2 {
			return nil
		}
		module, layer := parts[0], parts[1]
		if layer != "domain" && layer != "application" {
			return nil
		}

		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
				continue
			}
			file, err := parser.ParseFile(fset, filepath.Join(path, entry.Name()), nil, parser.ImportsOnly)
			if err != nil {
				return fmt.Errorf("parse %s: %w", entry.Name(), err)
			}
			checked[layer]++
			for _, spec := range file.Imports {
				imp, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return fmt.Errorf("unquote import in %s: %w", entry.Name(), err)
				}
				if err := checkImport(module, layer, imp); err != nil {
					t.Errorf("internal/%s/%s/%s imports %q: %v", module, layer, entry.Name(), imp, err)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal packages: %v", err)
	}
	if checked["domain"] == 0 || checked["application"] == 0 {
		t.Fatalf("architecture check found no files to verify: %v", checked)
	}
}

func checkImport(module, layer, imp string) error {
	forbiddenTech := []string{
		"net/http",
		"database/sql",
		"github.com/jackc/pgx",
		"github.com/go-chi/chi",
		"github.com/segmentio/kafka-go",
		"/adapters/",
		"/adapters",
		"go.opentelemetry.io/",
	}
	for _, bad := range forbiddenTech {
		if strings.Contains(imp, bad) {
			return fmt.Errorf("imports forbidden technology %q", bad)
		}
	}

	if !strings.HasPrefix(imp, modulePath) {
		return nil
	}
	internalPath := strings.TrimPrefix(imp, modulePath)
	switch {
	case strings.HasPrefix(internalPath, "cmd/"):
		return errors.New("imports the composition root")
	case strings.HasPrefix(internalPath, "internal/platform/"):
		return errors.New("imports technical platform infrastructure")
	}

	if layer == "domain" {
		allowedPrefix := "internal/" + module + "/domain"
		if !strings.HasPrefix(internalPath, allowedPrefix) {
			return fmt.Errorf("domain may only import its own domain package (allowed prefix %q)", allowedPrefix)
		}
	}
	return nil
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	root, err := filepath.Abs(filepath.Join(wd, "..", ".."))
	if err != nil {
		t.Fatalf("resolve repository root: %v", err)
	}
	return root
}
