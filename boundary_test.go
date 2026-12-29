// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestImportBoundaryRejectsCoreAndCrossCollectorImports is the CI gate that
// keeps a standalone collector repository standalone: no Eshu internal
// implementation imports (the Eshu core module lives at
// github.com/eshu-hq/eshu/go while the published SDK modules live under
// github.com/eshu-hq/eshu-sdk, a different prefix) and no cross-collector
// implementation imports. Only the published SDK modules, OpenTelemetry
// (spans the emission core already carries), yaml for the manifest shape
// tests, and client-go restricted to the kuberneteslive/clientgo adapter are
// allowed besides the standard library. The self-import prefix is derived
// from go.mod so renaming the module can never desync this allowlist.
func TestImportBoundaryRejectsCoreAndCrossCollectorImports(t *testing.T) {
	t.Parallel()

	violations, err := importViolations(".", allowedImportPrefixes(modulePath(t)))
	if err != nil {
		t.Fatalf("importViolations() error = %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("forbidden imports:\n%s", strings.Join(violations, "\n"))
	}
}

// clientgoDir is the single directory allowed to import the Kubernetes client
// libraries: the live backend adapter behind the ClientFactory seam. Every
// other package stays backend-neutral and unit-testable with fakes, so a
// client-go import outside this directory is a layering violation.
const clientgoDir = "kuberneteslive/clientgo"

// clientgoImportPrefixes are the Kubernetes client libraries and the AWS SDK
// v2 (and its smithy transport) the adapter may use and nothing else may. The
// AWS SDK is there for EKS auth only: assume the central role, describe the
// cluster, and presign the bearer token behind the ClientFactory seam.
func clientgoImportPrefixes() []string {
	return []string{
		"k8s.io/api", "k8s.io/apimachinery", "k8s.io/client-go",
		"github.com/aws/aws-sdk-go-v2", "github.com/aws/smithy-go",
	}
}

func allowedImportPrefixes(module string) []string {
	return []string{
		module,
		"github.com/eshu-hq/eshu-sdk/collector",
		"github.com/eshu-hq/eshu-sdk/factschema",
		"github.com/eshu-hq/eshu-sdk/otel",
		"github.com/eshu-hq/eshu-sdk/runtimecontract",
		"github.com/go-logr/logr",
		"go.opentelemetry.io/otel",
		"gopkg.in/yaml.v3",
	}
}

// importViolations parses every .go file under root and reports each import
// outside allowedPrefixes. Every directory is scanned, scripts/ and nested
// testdata/ included, so a forbidden import cannot hide in a helper tree. Only
// .git and the top-level testdata/ directory (fixture data, whose .go.txt
// files are not compiled) are skipped.
func importViolations(root string, allowedPrefixes []string) ([]string, error) {
	var violations []string
	walk := func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil {
				return relErr
			}
			if rel == ".git" || rel == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ImportsOnly)
		if err != nil {
			return err
		}
		inClientgo := path == clientgoDir || strings.HasPrefix(path, clientgoDir+"/")
		for _, imp := range file.Imports {
			target := strings.Trim(imp.Path.Value, `"`)
			allowed := false
			for _, prefix := range allowedPrefixes {
				if target == prefix || strings.HasPrefix(target, prefix+"/") {
					allowed = true
					break
				}
			}
			if !allowed && inClientgo {
				for _, prefix := range clientgoImportPrefixes() {
					if target == prefix || strings.HasPrefix(target, prefix+"/") {
						allowed = true
						break
					}
				}
			}
			if !allowed && !isStandardImport(target) {
				violations = append(violations, path+": "+target)
			}
		}
		return nil
	}
	if err := filepath.WalkDir(root, walk); err != nil {
		return nil, err
	}
	return violations, nil
}

// isStandardImport reports whether target is a standard-library import: it
// contains no dot in its first path segment.
func isStandardImport(target string) bool {
	first := target
	if i := strings.Index(first, "/"); i >= 0 {
		first = first[:i]
	}
	return !strings.Contains(first, ".")
}

// modulePath returns the module path from go.mod.
func modulePath(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if module, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(module)
		}
	}
	t.Fatal("go.mod has no module line")
	return ""
}

// TestNoDuplicateNonMainPackageNames proves no two directories declare the
// same non-main Go package name (for example a duplicate package collector
// split between the module root and an internal subpackage).
func TestNoDuplicateNonMainPackageNames(t *testing.T) {
	t.Parallel()

	seen := map[string]string{}
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == ".git" || path == "testdata" || strings.HasSuffix(path, "/testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.PackageClauseOnly)
		if err != nil {
			return err
		}
		name := file.Name.Name
		if name == "main" || strings.HasSuffix(name, "_test") {
			return nil
		}
		dir := filepath.Dir(path)
		if prev, ok := seen[name]; ok && prev != dir {
			t.Errorf("duplicate package %q in %q and %q", name, prev, dir)
		} else {
			seen[name] = dir
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir() error = %v", err)
	}
}

// TestEveryPackageHasDocGo proves every Go package directory carries a doc.go
// with the MIT SPDX header and a package doc comment.
func TestEveryPackageHasDocGo(t *testing.T) {
	t.Parallel()

	pkgDirs := map[string]bool{}
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == ".git" || path == "testdata" || strings.HasSuffix(path, "/testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		pkgDirs[filepath.Dir(path)] = true
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir() error = %v", err)
	}
	for dir := range pkgDirs {
		docPath := filepath.Join(dir, "doc.go")
		raw, err := os.ReadFile(docPath)
		if err != nil {
			t.Errorf("package directory %q is missing doc.go: %v", dir, err)
			continue
		}
		text := string(raw)
		if !strings.Contains(text, "SPDX-License-Identifier: MIT") {
			t.Errorf("%s is missing MIT SPDX license header", docPath)
		}
		file, err := parser.ParseFile(token.NewFileSet(), docPath, raw, parser.PackageClauseOnly|parser.ParseComments)
		if err != nil {
			t.Errorf("parse %s: %v", docPath, err)
			continue
		}
		if file.Doc == nil || strings.TrimSpace(file.Doc.Text()) == "" {
			t.Errorf("%s has no package doc comment", docPath)
		}
	}
}
