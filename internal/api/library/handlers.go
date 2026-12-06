// Package library serves the household's media library: its scan roots and scanner status, the
// items, the titles that need a look and the fixes for them, the *arr webhooks, the household's
// collections and ready-made sets, and the media server's collections and TMDB movie collections.
package library

import (
	"context"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/loomarr/loomarr/internal/api/httpcore"
	"github.com/loomarr/loomarr/internal/platform/settings"
	"github.com/loomarr/loomarr/internal/platform/store/channeldatastore"
	"github.com/loomarr/loomarr/internal/platform/store/channelstore"
)

// Store is the slice of the aggregate store these routes read directly: collections list the
// channels that use them, and a title's page reads when it next airs.
type Store interface {
	ListChannels(ctx context.Context) ([]channelstore.Channel, error)
	ChannelsNamingCollections(ctx context.Context) (map[string][]string, error)
	UpcomingAiringsForItem(ctx context.Context, libraryItemID string, now time.Time) ([]channeldatastore.UpcomingAiring, error)
}

// Deps is what the library routes need from the rest of the server. Every field is optional: a nil
// service leaves its routes answering 409, 501 or empty, as the API's nil-semantics describe.
type Deps struct {
	Store Store
	// LiveSettings reads the TMDB key the movie-collection route needs.
	LiveSettings settings.Reader
	// The Services, LibraryHooks, Collections and MovieCollections fields are copied from api.Options.
	Services         Services
	LibraryHooks     LibraryHookService
	Collections      CollectionService
	MovieCollections MovieCollectionService
	// LibraryImages renders many title images by hash in one read, leaving out any whose bytes
	// have not arrived. nil leaves every poster, logo, fanart and still out.
	LibraryImages func(ctx context.Context, hashes []string) map[string]*httpcore.ImageDTO
	// CandidatePoster adopts a candidate's poster and renders it once its bytes are here.
	CandidatePoster func(ctx context.Context, itemID, url string) *httpcore.ImageDTO
}

// Handlers serves the library routes.
type Handlers struct {
	store             Store
	liveSettings      settings.Reader
	services          Services
	libraryHooks      LibraryHookService
	collections       CollectionService
	movieCollections  MovieCollectionService
	libraryImagesFn   func(ctx context.Context, hashes []string) map[string]*httpcore.ImageDTO
	candidatePosterFn func(ctx context.Context, itemID, url string) *httpcore.ImageDTO
}

// candidatePoster renders a candidate's poster once the image service has its bytes, or nil.
func (s *Handlers) candidatePoster(ctx context.Context, itemID, url string) *httpcore.ImageDTO {
	if s.candidatePosterFn == nil || url == "" {
		return nil
	}
	return s.candidatePosterFn(ctx, itemID, url)
}

// New returns the library handlers over d.
func New(d Deps) *Handlers {
	return &Handlers{
		store: d.Store, liveSettings: d.LiveSettings, services: d.Services, libraryHooks: d.LibraryHooks,
		collections: d.Collections, movieCollections: d.MovieCollections,
		libraryImagesFn: d.LibraryImages, candidatePosterFn: d.CandidatePoster,
	}
}

// Register mounts every route this package serves.
func (s *Handlers) Register(api huma.API) {
	s.registerLibrary(api) // also mounts the hooks, items, needs and household-collection routes
	s.registerCollections(api)
	s.registerMovieCollections(api)
}
