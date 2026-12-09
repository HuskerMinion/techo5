package boot

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// Run points crypto/x509 at its root certificates (setup.ApplyRoots) before it restores the components:
// crypto/x509 reads them at the first certificate checked and never again, and restoring one can
// already connect. Nothing else would catch the call moving below it, so the order is read from Run.
func TestRunAppliesTheRootsBeforeRestoring(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "boot.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var roots, restore token.Pos
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Run" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "ApplyRoots" && roots == token.NoPos {
				roots = call.Pos()
			}
			// The components are restored in restoreComponents, which calls the registry's Restore.
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "restoreComponents" && restore == token.NoPos {
				restore = call.Pos()
			}
			return true
		})
	}
	switch {
	case roots == token.NoPos:
		t.Fatal("Run does not call setup.ApplyRoots")
	case restore == token.NoPos:
		t.Fatal("Run no longer restores the components: say here where the roots must come before")
	case roots > restore:
		t.Error("Run restores the components before it applies the roots")
	}
}
