package library

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

// widestRole caps the methods any interface in this package declares, so a handler group keeps
// asking for the roles it calls instead of one wide service.
const widestRole = 10

func TestInterfacesStayNarrow(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	seen := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			spec, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			iface, ok := spec.Type.(*ast.InterfaceType)
			if !ok {
				return true
			}
			seen++
			methods := 0
			for _, f := range iface.Methods.List {
				if _, isFunc := f.Type.(*ast.FuncType); isFunc {
					methods += len(f.Names)
				}
			}
			if methods > widestRole {
				t.Errorf("%s declares %d methods, above %d: split it along its handler groups", spec.Name.Name, methods, widestRole)
			}
			return true
		})
	}
	if seen == 0 {
		t.Fatal("found no interfaces: the guard checks nothing")
	}
}
