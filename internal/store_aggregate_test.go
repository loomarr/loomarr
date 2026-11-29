package internal_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/loomarr/loomarr/internal/platform/store"
)

// store.Store is the full union of the persistence roles, held by the composition root and the
// conformance suite. A consumer takes the narrow interface it uses instead, so the union only ever
// shrinks. aggregateStoreRoles is the number of roles it embeds today; lower it when one goes.
const aggregateStoreRoles = 45

func TestAggregateStoreDoesNotGrow(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("platform", "store", "store.go"), nil, 0)
	if err != nil {
		t.Fatalf("parse store.go: %v", err)
	}
	roles, ok := embeddedRoles(file, "Store")
	if !ok {
		t.Fatal("store.go declares no Store interface — the guard would pass over nothing")
	}
	switch {
	case roles > aggregateStoreRoles:
		t.Errorf("store.Store embeds %d roles, above %d: add a narrow interface at the consumer instead",
			roles, aggregateStoreRoles)
	case roles < aggregateStoreRoles:
		t.Errorf("store.Store embeds %d roles, below %d: lower aggregateStoreRoles", roles, aggregateStoreRoles)
	}
}

// aggregateStoreMethods is the size of store.Store's method set. Splitting a role into narrower ones
// leaves it unchanged. A new persistence method raises it in the same PR, so the growth is reviewed
// rather than incidental; lower it when a method goes.
const aggregateStoreMethods = 374

func TestAggregateStoreMethodsDoNotGrow(t *testing.T) {
	methods := reflect.TypeFor[store.Store]().NumMethod()
	switch {
	case methods > aggregateStoreMethods:
		t.Errorf("store.Store has %d methods, above %d: raise aggregateStoreMethods with the new "+
			"method, on the narrowest role that owns it", methods, aggregateStoreMethods)
	case methods < aggregateStoreMethods:
		t.Errorf("store.Store has %d methods, below %d: lower aggregateStoreMethods", methods, aggregateStoreMethods)
	}
}

// widestStoreRole caps the methods any role interface in store.go declares itself. A role that
// outgrows it splits along its sub-areas into roles it embeds, the way ClipStore embeds its artwork,
// taxonomy, variant and defect roles. Lower it when the widest role narrows.
const widestStoreRole = 26

// wideStoreRoles are the roles above widestStoreRole today, at their current size; each may only
// shrink. UserStore keeps device pairing beside sessions on purpose: both answer who may act.
var wideStoreRoles = map[string]int{
	"UserStore": 34,
}

func TestStoreRolesStayNarrow(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("platform", "store", "store.go"), nil, 0)
	if err != nil {
		t.Fatalf("parse store.go: %v", err)
	}
	counts := ownMethods(file)
	widest, widestName := 0, ""
	for name, count := range counts {
		if name == "Store" {
			continue
		}
		if limit, wide := wideStoreRoles[name]; wide {
			switch {
			case count > limit:
				t.Errorf("store.%s declares %d methods, above its %d: split it along its sub-areas", name, count, limit)
			case count < limit:
				t.Errorf("store.%s declares %d methods, below %d: lower its wideStoreRoles entry", name, count, limit)
			}
			continue
		}
		if count > widestStoreRole {
			t.Errorf("store.%s declares %d methods, above %d: split it along its sub-areas", name, count, widestStoreRole)
		}
		if count > widest {
			widest, widestName = count, name
		}
	}
	for name, limit := range wideStoreRoles {
		if limit <= widestStoreRole {
			t.Errorf("wideStoreRoles holds store.%s at %d, within the %d cap — remove it", name, limit, widestStoreRole)
		}
		if _, ok := counts[name]; !ok {
			t.Errorf("wideStoreRoles names store.%s, which store.go no longer declares — remove it", name)
		}
	}
	if widest == 0 {
		t.Fatal("store.go declares no role interfaces — the guard would pass over nothing")
	}
	if widest < widestStoreRole {
		t.Errorf("the widest role, store.%s, declares %d methods, below %d: lower widestStoreRole",
			widestName, widest, widestStoreRole)
	}
}

// ownMethods counts, for each interface the file declares, the methods it names itself; embedded
// interfaces do not count.
func ownMethods(file *ast.File) map[string]int {
	counts := map[string]int{}
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		iface, ok := spec.Type.(*ast.InterfaceType)
		if !ok {
			return true
		}
		counts[spec.Name.Name] = 0
		for _, member := range iface.Methods.List {
			counts[spec.Name.Name] += len(member.Names)
		}
		return false
	})
	return counts
}

func TestOwnMethodsCountsNamedMethodsOnly(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", `package store
type Wide interface {
	Narrow
	A() error
	B() error
}
type Narrow interface{ C() }
type NotARole struct{ D func() }`, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := ownMethods(file)
	if len(got) != 2 || got["Wide"] != 2 || got["Narrow"] != 1 {
		t.Errorf("ownMethods = %v; want map[Narrow:1 Wide:2]", got)
	}
}

// embeddedRoles counts the interfaces the named interface embeds; its own methods do not count.
func embeddedRoles(file *ast.File, name string) (count int, found bool) {
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.TypeSpec)
		if !ok || spec.Name.Name != name {
			return true
		}
		iface, ok := spec.Type.(*ast.InterfaceType)
		if !ok {
			return true
		}
		found = true
		for _, member := range iface.Methods.List {
			if len(member.Names) == 0 {
				count++
			}
		}
		return false
	})
	return count, found
}

func TestEmbeddedRolesCountsEmbedsOnly(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "fixture.go", `package store
type Other interface{ A }
type Store interface {
	TitleStore
	other.ChannelStore
	Close() error
}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if count, found := embeddedRoles(file, "Store"); !found || count != 2 {
		t.Errorf("embeddedRoles = %d, %t; want 2, true", count, found)
	}
	if _, found := embeddedRoles(file, "Missing"); found {
		t.Error("embeddedRoles found an interface the file does not declare")
	}
}
