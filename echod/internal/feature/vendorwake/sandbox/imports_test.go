package sandbox

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	unixPkgPath       = "golang.org/x/sys/unix"
	sandboxPkgPath    = "github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
	vendorwakePkgPath = "github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
)

// TestImportAllowList verifies that every .go file in the sandbox package, in
// vendorwake, and in cmd/vendorwake-exec imports ONLY the Go standard library,
// golang.org/x/sys/unix, and (for cmd/vendorwake-exec) the sandbox package
// itself. This guarantees vendorwake-exec never pulls in echod's component,
// hardware, feature, config, or layout packages.
func TestImportAllowList(t *testing.T) {
	dirs := []struct {
		name         string
		dir          string
		allowSandbox bool
	}{
		{
			name:         "sandbox",
			dir:          ".",
			allowSandbox: false,
		},
		{
			name:         "cmd/vendorwake-exec",
			dir:          filepath.Join("..", "..", "..", "..", "cmd", "vendorwake-exec"),
			allowSandbox: true,
		},
		{
			// vendorwake-exec's adopt subcommand imports vendorwake, so vendorwake keeps the same rule.
			name:         "vendorwake",
			dir:          "..",
			allowSandbox: true,
		},
	}

	fset := token.NewFileSet()
	for _, target := range dirs {
		entries, err := os.ReadDir(target.dir)
		if err != nil {
			t.Fatalf("read %s (%s): %v", target.name, target.dir, err)
		}
		goFiles := 0
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			goFiles++
			fullPath := filepath.Join(target.dir, entry.Name())
			file, err := parser.ParseFile(fset, fullPath, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse imports in %s: %v", fullPath, err)
			}
			for _, spec := range file.Imports {
				pkgPath, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatalf("unquote import %s in %s: %v", spec.Path.Value, fullPath, err)
				}
				if isAllowedImport(pkgPath, target.allowSandbox) {
					continue
				}
				t.Errorf("%s/%s imports disallowed package %q (only stdlib, %s%s are allowed)",
					target.name, entry.Name(), pkgPath, unixPkgPath, func() string {
						if target.allowSandbox {
							return ", and " + sandboxPkgPath
						}
						return ""
					}())
			}
		}
		if goFiles == 0 {
			t.Fatalf("expected at least one .go file in %s (%s), found 0", target.name, target.dir)
		}
	}
}

func isAllowedImport(pkgPath string, allowSandbox bool) bool {
	if pkgPath == unixPkgPath {
		return true
	}
	if allowSandbox && pkgPath == sandboxPkgPath {
		return true
	}
	// vendorwake is held to the same list (its own entry above), so the launcher may import it.
	if allowSandbox && pkgPath == vendorwakePkgPath {
		return true
	}
	// Go standard library packages never have a dot in their first path segment.
	first, _, _ := strings.Cut(pkgPath, "/")
	return first != "" && !strings.Contains(first, ".")
}
