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
	unixPkgPath         = "golang.org/x/sys/unix"
	sandboxPkgPath      = "github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/sandbox"
	vendorwakePkgPath   = "github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake"
	elfreadPkgPath      = "github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/elfread"
	extractPkgPath      = "github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extract"
	extractprotoPkgPath = "github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/extractproto"
	keywordsPkgPath     = "github.com/HuskerMinion/techo5/echod/internal/feature/vendorwake/keywords"
	brotliPkgPath       = "github.com/andybalholm/brotli"
	xzPkgPath           = "github.com/ulikunitz/xz"
	zstdPkgPath         = "github.com/klauspost/compress/zstd"
	protowirePkgPath    = "google.golang.org/protobuf/encoding/protowire"
)

// TestImportAllowList enforces tight dependency boundaries across the
// vendorwake launcher, sandbox, ELF reader, protocol, and extractor packages:
//   - sandbox: stdlib + golang.org/x/sys/unix only
//   - elfread: stdlib only
//   - keywords: stdlib only (which keyword folders a copy takes, shared by the three below)
//   - vendorwake: stdlib + golang.org/x/sys/unix + sandbox + elfread + keywords + vendorwake only
//   - cmd/vendorwake-exec: stdlib + golang.org/x/sys/unix + sandbox + elfread + keywords + vendorwake + extract + extractproto only
//   - extractproto: stdlib + keywords only
//   - extract: stdlib + elfread + keywords + the compression/wire modules in go.mod (brotli, xz, zstd, protowire) only
//
// This guarantees vendorwake-exec never pulls in echod's component, hardware,
// feature, config, or layout packages, and that extract/extractproto are only
// allowed in cmd/vendorwake-exec (never in sandbox, elfread, or vendorwake).
func TestImportAllowList(t *testing.T) {
	dirs := []struct {
		name    string
		dir     string
		allowed []string
	}{
		{
			name:    "sandbox",
			dir:     ".",
			allowed: []string{unixPkgPath},
		},
		{
			name:    "elfread",
			dir:     filepath.Join("..", "elfread"),
			allowed: nil, // Go standard library only.
		},
		{
			name:    "keywords",
			dir:     filepath.Join("..", "keywords"),
			allowed: nil, // Go standard library only.
		},
		{
			name: "cmd/vendorwake-exec",
			dir:  filepath.Join("..", "..", "..", "..", "cmd", "vendorwake-exec"),
			allowed: []string{
				unixPkgPath,
				sandboxPkgPath,
				elfreadPkgPath,
				keywordsPkgPath,
				vendorwakePkgPath,
				extractPkgPath,
				extractprotoPkgPath,
			},
		},
		{
			// vendorwake-exec's adopt subcommand imports vendorwake, so vendorwake keeps
			// the stricter boundary and must never import extract or extractproto.
			name: "vendorwake",
			dir:  "..",
			allowed: []string{
				unixPkgPath,
				sandboxPkgPath,
				elfreadPkgPath,
				keywordsPkgPath,
				vendorwakePkgPath,
			},
		},
		{
			name:    "extractproto",
			dir:     filepath.Join("..", "extractproto"),
			allowed: []string{keywordsPkgPath},
		},
		{
			name: "extract",
			dir:  filepath.Join("..", "extract"),
			allowed: []string{
				elfreadPkgPath,
				keywordsPkgPath,
				brotliPkgPath,
				xzPkgPath,
				zstdPkgPath,
				protowirePkgPath,
			},
		},
	}

	fset := token.NewFileSet()
	for _, target := range dirs {
		allowSet := make(map[string]bool, len(target.allowed))
		for _, p := range target.allowed {
			allowSet[p] = true
		}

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
				if isStdlibImport(pkgPath) || allowSet[pkgPath] {
					continue
				}
				t.Errorf("%s/%s imports disallowed package %q (allowed non-stdlib: %v)",
					target.name, entry.Name(), pkgPath, target.allowed)
			}
		}
		if goFiles == 0 {
			t.Fatalf("expected at least one .go file in %s (%s), found 0", target.name, target.dir)
		}
	}
}

func isStdlibImport(pkgPath string) bool {
	// Go standard library packages never have a dot in their first path segment.
	first, _, _ := strings.Cut(pkgPath, "/")
	return first != "" && !strings.Contains(first, ".")
}
