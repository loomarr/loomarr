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

// interfaceWidths counts each interface's full method set: its own methods plus those of the
// interfaces it embeds from the same files, each distinct name once. An embedded interface the files do not declare (one
// from another package, or a type-set term) cannot be counted, so it is a problem in itself.
func interfaceWidths(files []*ast.File) (map[string]int, []string) {
	declared := map[string]*ast.InterfaceType{}
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			if spec, ok := n.(*ast.TypeSpec); ok {
				if iface, ok := spec.Type.(*ast.InterfaceType); ok {
					declared[spec.Name.Name] = iface
				}
			}
			return true
		})
	}
	var problems []string
	var collect func(name string, iface *ast.InterfaceType, path, methods map[string]bool)
	collect = func(name string, iface *ast.InterfaceType, path, methods map[string]bool) {
		for _, f := range iface.Methods.List {
			if _, isFunc := f.Type.(*ast.FuncType); isFunc {
				for _, method := range f.Names {
					methods[method.Name] = true
				}
				continue
			}
			embedded, ok := f.Type.(*ast.Ident)
			if !ok || declared[embedded.Name] == nil || path[embedded.Name] {
				problems = append(problems, name+" embeds a type the guard cannot count")
				continue
			}
			path[embedded.Name] = true
			collect(name, declared[embedded.Name], path, methods)
			delete(path, embedded.Name)
		}
	}
	widths := map[string]int{}
	for name, iface := range declared {
		methods := map[string]bool{}
		collect(name, iface, map[string]bool{name: true}, methods)
		widths[name] = len(methods)
	}
	return widths, problems
}

func parsePackageSources(t *testing.T) []*ast.File {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	return files
}

func TestInterfacesStayNarrow(t *testing.T) {
	widths, problems := interfaceWidths(parsePackageSources(t))
	if len(widths) == 0 {
		t.Fatal("found no interfaces: the guard checks nothing")
	}
	for _, problem := range problems {
		t.Error(problem)
	}
	for name, methods := range widths {
		if methods > widestRole {
			t.Errorf("%s declares %d methods, above %d: split it along its handler groups", name, methods, widestRole)
		}
	}
}

func TestInterfaceWidthsCountEmbeddedMethods(t *testing.T) {
	const src = `package x

import "io"

type A interface{ One(); Two() }
type B interface {
	A
	Three()
}
type C interface {
	B
	A
	Four()
}
type D interface{ io.Reader }
`
	file, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	widths, problems := interfaceWidths([]*ast.File{file})
	for name, want := range map[string]int{"A": 2, "B": 3, "C": 4} {
		if widths[name] != want {
			t.Errorf("%s counts %d methods, want %d", name, widths[name], want)
		}
	}
	if len(problems) != 1 || !strings.HasPrefix(problems[0], "D ") {
		t.Errorf("problems = %q, want one naming D's embedded io.Reader", problems)
	}
}
