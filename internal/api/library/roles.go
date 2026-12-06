package library

import (
	"context"

	"github.com/loomarr/loomarr/internal/api/httpcore"
	"github.com/loomarr/loomarr/internal/library/scan"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
)

// The library routes read the scanner's service (scan.Library) through the narrow roles below,
// one per handler group. A handler asks for the roles it calls and nothing else, so a test fakes
// only the role it exercises. The composition root hands the same concrete service to every field
// of Services.

// LibraryFolderService discovers, checks and records scan roots (Settings → Library folders).
type LibraryFolderService interface {
	List(ctx context.Context) (librarystore.LibraryRoots, error)
	Discover(ctx context.Context) (librarystore.LibraryRoots, []scan.SourceResult, error)
	Add(ctx context.Context, path string) error
	Replace(ctx context.Context, path string) error
	Browse(ctx context.Context, path string) (scan.Browsed, error)
	SetInUse(ctx context.Context, path string, inUse bool) error
	SetMapping(ctx context.Context, authority, authorityPath, local string) error
}

// LibraryStatusService reads what the status strip shows: the folders, what the scanner is doing,
// the file counts, the skipped files, the details lookups and the number of titles waiting on the
// maintainer.
type LibraryStatusService interface {
	List(ctx context.Context) (librarystore.LibraryRoots, error)
	Enabled() bool
	Progress() scan.Progress
	Importing() scan.ProgressSnapshot
	Counts(ctx context.Context) (librarystore.LibraryFileCounts, error)
	HeldTitles(ctx context.Context, root string) ([]string, int, error)
	Skipped(ctx context.Context) ([]librarystore.LibrarySkipped, error)
	Details(ctx context.Context) (scan.Details, error)
	NeedCount(ctx context.Context) (int, error)
}

// LibraryScanService starts scans and confirms the removals a scan held back.
type LibraryScanService interface {
	Rescan() error
	RefreshEverything(ctx context.Context) error
	ConfirmRemovals(ctx context.Context, root string) error
}

// LibraryTitleService reads titles, genres, facets and people. Item and Items take member: true
// to read only what a household member reads (librarystore.MemberLibraryItem); Items takes it in
// the query.
type LibraryTitleService interface {
	Items(ctx context.Context, q librarystore.LibraryItemQuery) (librarystore.LibraryItemPage, error)
	Genres(ctx context.Context, kind string, member bool) ([]librarystore.LibraryGenre, error)
	Facets(ctx context.Context, kind string, member bool) (librarystore.LibraryFacets, error)
	People(ctx context.Context, term, kind string, member bool, limit int) ([]librarystore.LibraryPerson, error)
	Person(ctx context.Context, id string, member bool) (librarystore.LibraryPerson, error)
	Item(ctx context.Context, id string, member bool) (scan.ItemDetail, error)
}

// LibraryCopyService maintains one title's files: its details, its copies and their trash.
type LibraryCopyService interface {
	UpdateDetails(ctx context.Context, id string) error
	CheckFiles(ctx context.Context, id string) error
	RemoveExtraCopy(ctx context.Context, id, path string) (undo string, err error)
	RestoreExtraCopy(ctx context.Context, id, undo string) error
}

// LibraryNeedsService reads what needs the maintainer: unmatched titles, the ones set aside,
// problem titles and episode orders (#2151 decision 53), and searches titles to match against.
type LibraryNeedsService interface {
	Needs(ctx context.Context) ([]scan.Need, error)
	Ignored(ctx context.Context, limit, offset int) ([]scan.IgnoredTitle, int, error)
	Problems(ctx context.Context) ([]librarystore.LibraryItemSummary, error)
	OrderNeeds(ctx context.Context) ([]scan.OrderNeed, error)
	SearchTitles(ctx context.Context, term, kind string) ([]scan.SearchHit, error)
}

// LibraryAnswerService records the maintainer's answers to the needs.
type LibraryAnswerService interface {
	Link(ctx context.Context, itemID string, id librarystore.LibraryID) error
	Ignore(ctx context.Context, itemID string) error
	Unanswer(ctx context.Context, itemID string) error
	IgnoreAll(ctx context.Context, itemIDs []string) error
	RestoreAll(ctx context.Context, itemIDs []string) error
	Keep(ctx context.Context, itemID string) error
	ChooseOrder(ctx context.Context, seriesID string, choice librarystore.LibraryOrderChoice, orderID string) error
}

// LibraryCollectionService reads, writes and copies collections and sets (#2151 step 12,
// decision 28). Collections, Collection and Sets take member: true to read only what a
// household member reads.
type LibraryCollectionService interface {
	Collections(ctx context.Context, member bool) ([]scan.Collection, error)
	Collection(ctx context.Context, id string, member bool) (scan.Collection, error)
	Sets(ctx context.Context, member bool) ([]scan.Set, error)
	CreateCollection(ctx context.Context, name, description string, items []string) (string, error)
	UpdateCollection(ctx context.Context, id, name, description string, items []string) error
	DeleteCollection(ctx context.Context, id string) error
	CopySet(ctx context.Context, id string) (string, error)
}

// Services is the scanner's service seen through each role. A nil role leaves the routes that
// need it answering 409.
type Services struct {
	Folders     LibraryFolderService
	Status      LibraryStatusService
	Scan        LibraryScanService
	Titles      LibraryTitleService
	Copies      LibraryCopyService
	Needs       LibraryNeedsService
	Answers     LibraryAnswerService
	Collections LibraryCollectionService
}

// ServicesOf hands the scanner's service to every role. A nil l leaves every role nil.
func ServicesOf(l *scan.Library) Services {
	if l == nil {
		return Services{}
	}
	return Services{
		Folders: l, Status: l, Scan: l, Titles: l, Copies: l, Needs: l, Answers: l, Collections: l,
	}
}

// configured is r, or the 409 a route answers when its service is not set up.
func configured[R comparable](r R) (R, error) {
	var none R
	if r == none {
		return none, httpcore.FeatureNotConfigured("Media folders unavailable", "The library scanner is not set up on this server.")
	}
	return r, nil
}

func (s *Handlers) folders() (LibraryFolderService, error) { return configured(s.services.Folders) }
func (s *Handlers) status() (LibraryStatusService, error)  { return configured(s.services.Status) }
func (s *Handlers) scans() (LibraryScanService, error)     { return configured(s.services.Scan) }
func (s *Handlers) titles() (LibraryTitleService, error)   { return configured(s.services.Titles) }
func (s *Handlers) copies() (LibraryCopyService, error)    { return configured(s.services.Copies) }
func (s *Handlers) needs() (LibraryNeedsService, error)    { return configured(s.services.Needs) }
func (s *Handlers) answers() (LibraryAnswerService, error) { return configured(s.services.Answers) }
func (s *Handlers) collectionBook() (LibraryCollectionService, error) {
	return configured(s.services.Collections)
}
