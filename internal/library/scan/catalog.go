package scan

import (
	"context"
	"encoding/json"

	"github.com/loomarr/loomarr/internal/library/inventory"
	mp "github.com/loomarr/loomarr/internal/library/metadataprovider"
	"github.com/loomarr/loomarr/internal/library/metadataprovider/precedence"
	"github.com/loomarr/loomarr/internal/library/scan/naming"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
)

// CatalogStore is the cache of catalog records the walk reads (#2151, decision 20). Only the
// Enricher fetches: a walk never waits on a catalog.
type CatalogStore interface {
	WantLibraryCatalog(ctx context.Context, keys []librarystore.LibraryCatalogKey) error
	LibraryCatalogRecord(ctx context.Context, key librarystore.LibraryCatalogKey) (string, bool, error)
}

// AnswerStore is the maintainer's Needs you answers the walk reads (#2151 step 11).
type AnswerStore interface {
	LibraryAnswerFor(ctx context.Context, origin librarystore.LibraryOrigin) (librarystore.LibraryAnswer, bool, error)
	KeptLibraryTitle(ctx context.Context, kind string, origin librarystore.LibraryOrigin, groups []librarystore.LibraryID) (bool, error)
	// LibraryEpisodeOrderFor is which order a show's files follow, by its catalog row (decision 53).
	LibraryEpisodeOrderFor(ctx context.Context, series librarystore.LibraryCatalogKey) (librarystore.LibraryEpisodeOrder, bool, error)
}

// linkRecord is the answer for a movie or series nothing else grounded, as a record: the catalog
// title the maintainer said it is, or the one a search agreed on. None, an ignore, or an answer
// that cannot be read says nothing.
func (im *Importer) linkRecord(ctx context.Context, kind mp.Kind, origin inventory.OriginKey) (mp.Record, bool) {
	if im.Answers == nil || (kind != mp.KindMovie && kind != mp.KindSeries) {
		return mp.Record{}, false
	}
	answer, ok, err := im.Answers.LibraryAnswerFor(ctx, libraryOrigin(origin))
	if err != nil {
		im.log().Warn("library scan: answer not read", "err", err)
		return mp.Record{}, false
	}
	if !ok || answer.ID.Value == "" || answer.Kind != string(kind) {
		return mp.Record{}, false
	}
	basis := mp.BasisLink
	if answer.By == librarystore.AnsweredBySearch {
		basis = mp.BasisSearch
	}
	return mp.Record{
		Source: mp.Source{Basis: basis}, Kind: kind,
		IDs: []mp.ExternalID{externalID(answer.ID)},
	}, true
}

// HomeVideoGenre is the genre of a title the maintainer kept as a home video.
const HomeVideoGenre = "Home videos"

// nameHomeVideo splits a home video's file or folder name into its title and year, as the
// catalog's search reads a name (saidBy).
func nameHomeVideo(facts *inventory.ItemFacts) {
	if s := saidBy(facts.Name); s.title != "" {
		facts.Name, facts.ProductionYear = s.title, s.year
	}
}

// movieGroups are the ids a movie file shares with its title's other files before any catalog
// names it: its set of parts, and its copies in the film's own folder.
func movieGroups(root string, file naming.File) []librarystore.LibraryID {
	var out []librarystore.LibraryID
	if file.Part > 0 && file.PartSet != "" {
		out = append(out, librarystore.LibraryID{Namespace: naming.PartsNamespace, Value: naming.PartsID(file.PartSet)})
	}
	if key := filmCopyID(root, file.Rel, "", 0); key != "" {
		out = append(out, librarystore.LibraryID{Namespace: filmCopiesNamespace, Value: key})
	}
	return out
}

// filesOnly is in without anything a sidecar, an app or a catalog says of the title: what its
// files are, and no id, name or detail.
func filesOnly(in precedence.Input) precedence.Input {
	out := precedence.Input{Kind: in.Kind}
	for _, r := range in.Records {
		out.Records = append(out.Records, mp.Record{Source: r.Source, Kind: r.Kind, Files: r.Files, Numbering: r.Numbering})
	}
	return out
}

// keptHome reports whether this movie or series belongs to a title the maintainer kept as a home
// video: the answer is the title's, so it covers every file of it, by the file's own origin or by
// the group it joins its title by. An answer that cannot be read says nothing.
func (im *Importer) keptHome(ctx context.Context, kind mp.Kind, origin inventory.OriginKey, groups []librarystore.LibraryID) bool {
	if im.Answers == nil || (kind != mp.KindMovie && kind != mp.KindSeries) {
		return false
	}
	kept, err := im.Answers.KeptLibraryTitle(ctx, string(kind), libraryOrigin(origin), groups)
	if err != nil {
		im.log().Warn("library scan: answer not read", "err", err)
		return false
	}
	return kept
}

// libraryID is id as the store keeps it; externalID, the store's id back.
func libraryID(id mp.ExternalID) librarystore.LibraryID {
	return librarystore.LibraryID{Namespace: string(id.Namespace), Value: id.Value}
}

func externalID(id librarystore.LibraryID) mp.ExternalID {
	return mp.ExternalID{Namespace: mp.Namespace(id.Namespace), Value: id.Value}
}

// CatalogKeys is what the catalog provider fetches, in the order it declares it
// (Capabilities.Resolves). The Library names no catalog of its own: a title's catalog row is the
// first of its ids the provider can fetch, so swapping the provider swaps the rows, not the code.
// None fetches nothing.
type CatalogKeys []mp.Resolvable

// For is the catalog row a title's details come from: the first resolvable for kind whose
// namespace one of ids is in (an episode's by its own id, never its season and number; decision
// 53). A title with none, or a kind the provider does not fetch, has the zero key. The key's
// provider is the namespace the Enricher fetches it by.
func (c CatalogKeys) For(kind mp.Kind, ids []mp.ExternalID) librarystore.LibraryCatalogKey {
	for _, r := range c {
		if r.Kind != kind {
			continue
		}
		for _, id := range ids {
			if id.Namespace == r.Namespace && id.Value != "" {
				return librarystore.LibraryCatalogKey{Provider: string(r.Namespace), Kind: string(kind), ExternalID: id.Value}
			}
		}
	}
	return librarystore.LibraryCatalogKey{}
}

// catalogMisses reports whether the catalog was asked for key and has no such title.
func (im *Importer) catalogMisses(ctx context.Context, key librarystore.LibraryCatalogKey) bool {
	if im.Catalog == nil || key.String() == "" {
		return false
	}
	raw, fetched, err := im.Catalog.LibraryCatalogRecord(ctx, key)
	return err == nil && fetched && raw == ""
}

// catalogRecord is the cached record for key. A key not fetched yet is noted as wanted, so the
// Enricher fetches it, and reported as waiting: a title written without it is written again on a
// later pass (#3565). A catalog that does not know the title, or a cache that cannot be read, says
// nothing and waits for nothing.
func (im *Importer) catalogRecord(ctx context.Context, key librarystore.LibraryCatalogKey) (rec mp.Record, ok, waiting bool) {
	if im.Catalog == nil || key.String() == "" {
		return mp.Record{}, false, false
	}
	raw, fetched, err := im.Catalog.LibraryCatalogRecord(ctx, key)
	if err != nil {
		im.log().Warn("library scan: catalog record not read", "catalog", key.String(), "err", err)
		return mp.Record{}, false, false
	}
	if !fetched {
		if err := im.Catalog.WantLibraryCatalog(ctx, []librarystore.LibraryCatalogKey{key}); err != nil {
			im.log().Warn("library scan: catalog record not asked for", "catalog", key.String(), "err", err)
		}
		return mp.Record{}, false, true
	}
	if raw == "" {
		return mp.Record{}, false, false
	}
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		im.log().Warn("library scan: catalog record unreadable", "catalog", key.String(), "err", err)
		return mp.Record{}, false, false
	}
	return rec, true, false
}
