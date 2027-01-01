package sandbox

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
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
	brotliPkgPath       = "github.com/HuskerMinion/techo5/echod/third_party/brotlidec"
	brotliTestPkgPath   = "github.com/andybalholm/brotli" // the tests' compressor; it imports net/http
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
//   - extract: stdlib + elfread + keywords + the compression/wire modules in go.mod (brotlidec, xz, zstd, protowire) only
//     (and in its tests, upstream brotli)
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
			isTest := strings.HasSuffix(entry.Name(), "_test.go")
			file, err := parser.ParseFile(fset, fullPath, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse imports in %s: %v", fullPath, err)
			}
			for _, spec := range file.Imports {
				pkgPath, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatalf("unquote import %s in %s: %v", spec.Path.Value, fullPath, err)
				}
				if isStdlibImport(pkgPath) || allowSet[pkgPath] || (isTest && target.name == "extract" && pkgPath == brotliTestPkgPath) {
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

// TestHelpersCarryNoNetworkCode keeps Go's HTTP and TLS code out of the two programs the devices carry
// for reading Fire OS files: neither talks to the network, and one import of net/http, by a dependency
// too, added 1.6 MB to vendorwake-exec and 0.5 MB to vendorwake.wasm.gz.
func TestHelpersCarryNoNetworkCode(t *testing.T) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command here")
	}
	for _, p := range []struct{ dir, goos, goarch string }{
		{"vendorwake-exec", "linux", "arm"},
		{"vendorwake-wasm", "js", "wasm"},
	} {
		cmd := exec.Command(goTool, "list", "-deps", ".")
		cmd.Dir = filepath.Join("..", "..", "..", "..", "cmd", p.dir)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+p.goos, "GOARCH="+p.goarch, "GOFLAGS=")
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list -deps %s: %v\n%s", p.dir, err, stderr.String())
		}
		deps := strings.Fields(string(out))
		if len(deps) < 50 {
			t.Fatalf("%s: only %d dependencies listed", p.dir, len(deps))
		}
		for _, d := range deps {
			if d == "net" || d == "net/http" || d == "crypto/tls" || d == "crypto/x509" {
				t.Errorf("%s links %s", p.dir, d)
			}
		}
	}
}

func isStdlibImport(pkgPath string) bool {
	// Go standard library packages never have a dot in their first path segment.
	first, _, _ := strings.Cut(pkgPath, "/")
	return first != "" && !strings.Contains(first, ".")
}
