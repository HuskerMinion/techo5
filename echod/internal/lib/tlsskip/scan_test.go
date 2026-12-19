package tlsskip

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const tlsskipImportPath = "github.com/HuskerMinion/techo5/echod/internal/lib/tlsskip"

// notWrapped lists every non-test http.Transport literal under echod/internal that intentionally
// stays outside the "Skip certificate checks" switch, keyed by "<relpath>:<decl>".
var notWrapped = map[string]string{
	"update/trust.go:RoundTrip":                                  "updates believe only the release key and the image's own roots, never the switch or the owner's CA",
	"feature/tailscale/localapi.go:newLocalAPI":                  "unix socket",
	"lib/reolink/reolink.go:client":                              "pinned certificate",
	"feature/detect/clipsend.go:clientFor":                       "owner-pinned certificate; uploads private audio",
	"feature/portal/detect.go:newChecker":                        "captive-portal detection must see the network's real certificate",
	"feature/assistant/web.go:pageClient":                        "public web pages only; the switch is for servers at home",
	"feature/vendorwake/rangefeed/httprange.go:newHTTPTransport": "plain http:// only (no TLS), created per job",
	"update/own.go:ownClient":                                    "plain http:// to the owner's own network only (no TLS); its https side is publicTransport, which never takes the switch",
}

// Every non-test http.Transport literal under echod/internal must either be wrapped with
// tlsskip.Wrap or be listed explicitly in notWrapped with a reason, so a new HTTP client cannot
// silently ignore "Skip certificate checks".
func TestAllHTTPTransportsWrappedOrExcluded(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "lib", "tlsskip", "tlsskip.go")); err != nil {
		t.Fatal(err)
	}

	fset := token.NewFileSet()
	seen := map[string]int{}

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}

		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}

		httpAlias, skipAlias := importAliases(file)
		if httpAlias == "" {
			return nil
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)

		var ancestors []ast.Node
		ast.Inspect(file, func(n ast.Node) bool {
			if n == nil {
				ancestors = ancestors[:len(ancestors)-1]
				return false
			}
			if lit, ok := n.(*ast.CompositeLit); ok && isHTTPTransport(lit, httpAlias) {
				if !isWrappedWithTLSSkip(lit, ancestors, file, skipAlias) {
					key := rel + ":" + enclosingDecl(lit, ancestors)
					if _, allowed := notWrapped[key]; !allowed {
						pos := fset.Position(lit.Pos())
						t.Errorf("%s:%d (%s): http.Transport literal is not wrapped with tlsskip.Wrap and is not on the not-wrapped list", rel, pos.Line, key)
					} else {
						seen[key]++
						if seen[key] > 1 {
							pos := fset.Position(lit.Pos())
							t.Errorf("%s:%d (%s): multiple unwrapped http.Transport literals share one allowlist entry", rel, pos.Line, key)
						}
					}
				}
			}
			ancestors = append(ancestors, n)
			return true
		})

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for key := range notWrapped {
		if seen[key] == 0 {
			t.Errorf("not-wrapped allowlist entry %q no longer matches any unwrapped http.Transport literal", key)
		}
	}
}

func importAliases(file *ast.File) (httpAlias, skipAlias string) {
	for _, imp := range file.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		var name string
		if imp.Name != nil {
			if imp.Name.Name == "_" || imp.Name.Name == "." {
				continue
			}
			name = imp.Name.Name
		} else {
			if i := strings.LastIndex(p, "/"); i >= 0 {
				name = p[i+1:]
			} else {
				name = p
			}
		}
		switch p {
		case "net/http":
			httpAlias = name
		case tlsskipImportPath:
			skipAlias = name
		}
	}
	return httpAlias, skipAlias
}

func isHTTPTransport(lit *ast.CompositeLit, httpAlias string) bool {
	sel, ok := lit.Type.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Transport" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == httpAlias
}

func isWrappedWithTLSSkip(lit *ast.CompositeLit, ancestors []ast.Node, file *ast.File, skipAlias string) bool {
	if skipAlias == "" || len(ancestors) == 0 {
		return false
	}

	// Direct form: tlsskip.Wrap(&http.Transport{...})
	parent := ancestors[len(ancestors)-1]
	unary, ok := parent.(*ast.UnaryExpr)
	if !ok || unary.Op != token.AND {
		return false
	}
	if len(ancestors) >= 2 {
		if call, ok := ancestors[len(ancestors)-2].(*ast.CallExpr); ok && isWrapCall(call, skipAlias) {
			if len(call.Args) == 1 && call.Args[0] == unary {
				return true
			}
		}
	}

	// Variable form: var v = &http.Transport{...} or v := &http.Transport{...} passed to tlsskip.Wrap(v).
	if len(ancestors) < 2 {
		return false
	}
	var varName string
	var scope ast.Node = file
	for _, a := range ancestors {
		if fn, ok := a.(*ast.FuncDecl); ok {
			scope = fn
		}
	}
	switch gp := ancestors[len(ancestors)-2].(type) {
	case *ast.ValueSpec:
		for i, val := range gp.Values {
			if val == unary && i < len(gp.Names) {
				varName = gp.Names[i].Name
				break
			}
		}
	case *ast.AssignStmt:
		for i, rhs := range gp.Rhs {
			if rhs == unary && i < len(gp.Lhs) {
				if id, ok := gp.Lhs[i].(*ast.Ident); ok {
					varName = id.Name
				}
				break
			}
		}
	}
	if varName == "" {
		return false
	}

	wrapped := false
	ast.Inspect(scope, func(n ast.Node) bool {
		if wrapped {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok || !isWrapCall(call, skipAlias) || len(call.Args) != 1 {
			return true
		}
		if id, ok := call.Args[0].(*ast.Ident); ok && id.Name == varName {
			wrapped = true
			return false
		}
		return true
	})
	return wrapped
}

func isWrapCall(call *ast.CallExpr, skipAlias string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Wrap" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == skipAlias
}

func enclosingDecl(lit *ast.CompositeLit, ancestors []ast.Node) string {
	for _, a := range ancestors {
		if fn, ok := a.(*ast.FuncDecl); ok {
			return fn.Name.Name
		}
	}
	for i := len(ancestors) - 1; i >= 0; i-- {
		vs, ok := ancestors[i].(*ast.ValueSpec)
		if !ok || len(vs.Names) == 0 {
			continue
		}
		for idx, val := range vs.Values {
			if containsNode(val, lit) && idx < len(vs.Names) {
				return vs.Names[idx].Name
			}
		}
		return vs.Names[0].Name
	}
	return "<unknown>"
}

func containsNode(root, target ast.Node) bool {
	found := false
	ast.Inspect(root, func(n ast.Node) bool {
		if found {
			return false
		}
		if n == target {
			found = true
			return false
		}
		return true
	})
	return found
}
