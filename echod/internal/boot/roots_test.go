package boot

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// Run points crypto/x509 at its root certificates (setup.ApplyRoots) after first run's wipe
// (firstrun.Settle) and before it restores the components (restoreComponents, which calls the
// registry's Restore): a gift install's wipe is Settle's, so roots applied before it would still trust
// the last home's certificate authority on the new home's first start; and crypto/x509 reads them at the
// first certificate checked and never again, while restoring one can already connect. Nothing else would
// catch a call moving, so the order is read from Run, and the restore from restoreComponents.
func TestRunAppliesTheRootsAfterTheWipeAndBeforeRestoring(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "boot.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The first call of each in Run, by package (or receiver) and name, or by name for this package's own.
	calls := map[string]token.Pos{"firstrun.Settle": token.NoPos, "setup.ApplyRoots": token.NoPos, "restoreComponents": token.NoPos}
	firstCalls(file, "Run", calls)
	// restoreComponents is where the components are restored: it has to call Restore.
	restores := map[string]token.Pos{"Restore": token.NoPos}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Name.Name == "restoreComponents" {
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Restore" && restores["Restore"] == token.NoPos {
						restores["Restore"] = call.Pos()
					}
				}
				return true
			})
		}
	}
	settle, roots, restore := calls["firstrun.Settle"], calls["setup.ApplyRoots"], calls["restoreComponents"]
	switch {
	case roots == token.NoPos:
		t.Fatal("Run does not call setup.ApplyRoots")
	case settle == token.NoPos:
		t.Fatal("Run no longer calls firstrun.Settle: say here what wipes a gift install, for the roots to come after")
	case restore == token.NoPos || restores["Restore"] == token.NoPos:
		t.Fatal("Run no longer restores the components through restoreComponents: say here where the roots must come before")
	case roots < settle:
		t.Error("Run applies the roots before first run's wipe, so a gift install trusts the last home's certificate authority")
	case roots > restore:
		t.Error("Run restores the components before it applies the roots")
	}
}

// firstCalls records in calls where fn's body first calls each name it holds: pkg.Name (or recv.Name)
// for a selector, Name for a function of this package.
func firstCalls(file *ast.File, fn string, calls map[string]token.Pos) {
	for _, decl := range file.Decls {
		f, ok := decl.(*ast.FuncDecl)
		if !ok || f.Name.Name != fn {
			continue
		}
		ast.Inspect(f.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var name string
			switch fun := call.Fun.(type) {
			case *ast.Ident:
				name = fun.Name
			case *ast.SelectorExpr:
				name = fun.Sel.Name
				if pkg, ok := fun.X.(*ast.Ident); ok {
					name = pkg.Name + "." + name
				}
			default:
				return true
			}
			if pos, ok := calls[name]; ok && pos == token.NoPos {
				calls[name] = call.Pos()
			}
			return true
		})
	}
}
