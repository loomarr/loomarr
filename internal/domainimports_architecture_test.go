package internal_test

import (
	"go/build"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The aggregate store package does not name the domains it serves directly (#4706, #5097): it reads
// a domain's records only through the store cluster that implements the domain's role
// (identitystore, clipstore, proposalstore, ...), or through a dependency-free leaf both sides
// import (secretstore). The limit counts the root package's direct imports. The clusters still
// import their domains, so the store tree as a whole still depends on them transitively.
//
// platformDomainImportLimits is the ratchet. Each key is a platform package; its value is how many
// distinct non-platform internal packages it may import in a default build. The value may only
// fall: lowering it locks in a removal, and the test fails when the count is below it so a drop
// cannot go unrecorded.
var platformDomainImportLimits = map[string]int{
	// library/provision and library/inventory remain: the library redesign (#4860) owns that seam.
	modulePath + "/internal/platform/store": 2,
}

const platformPrefix = modulePath + "/internal/platform/"

// nonPlatformImports returns the sorted, distinct internal packages pkg imports outside
// internal/platform. Standard-library and third-party imports are not Loomarr packages.
func nonPlatformImports(pkg *build.Package) []string {
	seen := map[string]bool{}
	for _, imp := range pkg.Imports {
		if !strings.HasPrefix(imp, modulePath+"/internal/") || strings.HasPrefix(imp, platformPrefix) {
			continue
		}
		seen[imp] = true
	}
	out := make([]string, 0, len(seen))
	for imp := range seen {
		out = append(out, imp)
	}
	sort.Strings(out)
	return out
}

func TestPlatformPackagesImportNoMoreDomainsThanTheirLimit(t *testing.T) {
	pkgs := loomarrPackages(t)
	for _, path := range sortedStrings(platformDomainImportLimits) {
		limit := platformDomainImportLimits[path]
		pkg, ok := pkgs[path]
		if !ok {
			t.Errorf("%s is in platformDomainImportLimits but is not a package — remove its entry", path)
			continue
		}
		imports := nonPlatformImports(pkg)
		switch {
		case len(imports) > limit:
			t.Errorf("%s imports %d non-platform packages, limit %d: %v. Platform persistence must not "+
				"depend on the domains it serves: name the domain's records through the store cluster "+
				"that implements its role, or move the shared value type to a dependency-free leaf "+
				"(#5097).", path, len(imports), limit, imports)
		case len(imports) < limit:
			t.Errorf("%s imports %d non-platform packages, below its limit %d: %v. Lower the limit in "+
				"platformDomainImportLimits to %d so the removal cannot regress.",
				path, len(imports), limit, imports, len(imports))
		}
	}
}

func TestNonPlatformImportsCountsOnlyDistinctDomainPackages(t *testing.T) {
	const domainA = modulePath + "/internal/proposals"
	const domainB = modulePath + "/internal/library/provision"
	pkg := &build.Package{Imports: []string{
		"context",
		"github.com/jackc/pgx/v5",
		modulePath + "/internal/platform/store/storedb",
		modulePath + "/internal/platform/holidayvocab",
		domainB,
		domainA,
		domainA,
	}}
	if got, want := nonPlatformImports(pkg), []string{domainB, domainA}; !slices.Equal(got, want) {
		t.Fatalf("non-platform imports = %v, want %v", got, want)
	}

	// A domain import added to a package at its limit is what the ratchet exists to reject.
	pkg.Imports = append(pkg.Imports, modulePath+"/internal/people/access")
	if got := len(nonPlatformImports(pkg)); got != 3 {
		t.Fatalf("with a new domain import the count = %d, want 3 (over a limit of 2)", got)
	}
}

func sortedStrings[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
