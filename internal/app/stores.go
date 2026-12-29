package app

import (
	"context"
	"database/sql"
	"io"

	"github.com/loomarr/loomarr/internal/channels"
	"github.com/loomarr/loomarr/internal/channels/approval"
	"github.com/loomarr/loomarr/internal/filler"
	"github.com/loomarr/loomarr/internal/filler/operator"
	"github.com/loomarr/loomarr/internal/filler/pod"
	"github.com/loomarr/loomarr/internal/filler/records"
	"github.com/loomarr/loomarr/internal/filler/splitstage"
	"github.com/loomarr/loomarr/internal/filler/storeadapter"
	"github.com/loomarr/loomarr/internal/library/inventory"
	"github.com/loomarr/loomarr/internal/library/resolvers"
	"github.com/loomarr/loomarr/internal/people/contact"
	"github.com/loomarr/loomarr/internal/platform/holidayvocab"
	"github.com/loomarr/loomarr/internal/platform/housekeeping"
	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/clipstore"
	"github.com/loomarr/loomarr/internal/platform/store/identitystore"
	"github.com/loomarr/loomarr/internal/platform/store/librarystore"
	"github.com/loomarr/loomarr/internal/platform/store/secretstore"
	"github.com/loomarr/loomarr/internal/platform/store/storedb"
	playoutguide "github.com/loomarr/loomarr/internal/playout/guide"
	"github.com/loomarr/loomarr/internal/playout/resolve"
	"github.com/loomarr/loomarr/internal/proposals/accept"
	"github.com/loomarr/loomarr/internal/proposals/quality"
)

// A builder takes a struct of the roles it hands on, not the aggregate store.Store: the struct says
// what the builder can reach. Each is filled from the one store Build holds; a nil store leaves
// every role nil, and the builder skips what needs persistence. foundationStores and curatedStores
// carry present, set by their constructors, so their builders check that one flag; a struct that
// embeds nil roles is itself a non-nil interface, so presence is not read from the roles.

// playoutStores is what playout, its backend transition and its lifecycle reach.
type playoutStores struct {
	settings  store.SettingStore
	channels  store.ChannelStore
	titles    playoutguide.TitleReader
	clipPlays resolve.ClipPlayRecorder
	airings   resolve.AiringRecorder
	codecs    resolve.CodecWriter
	audio     resolve.LibraryAudioReader
	files     resolve.LibraryFileReader
	video     resolve.LibraryVideoReader
	subtitles resolve.LibrarySubtitleReader
	itemFacts librarystore.LibraryItemFactsReader
	inventory inventory.Repository
	analyses  inventory.AnalysisStore
	upcoming  upcomingWriter
}

func newPlayoutStores(st store.Store) playoutStores {
	if st == nil {
		return playoutStores{}
	}
	return playoutStores{
		settings: st, channels: st, titles: st, clipPlays: st, airings: st, codecs: st,
		audio: st, files: st, video: st, subtitles: st, itemFacts: st,
		inventory: st, analyses: st, upcoming: st,
	}
}

// channelsStores adds what the channel engine and its sweep reach.
type channelsStores struct {
	playout      playoutStores
	engine       channels.EngineStore
	availability channels.AvailabilityStore
	observations quality.ObservationRecorder
	episodes     librarystore.LibraryEpisodeReader
	library      librarystore.LibraryTitleReader
	collections  resolvers.OwnCollections
	networks     librarystore.LibraryNetworkReader
}

func newChannelsStores(st store.Store) channelsStores {
	if st == nil {
		return channelsStores{}
	}
	return channelsStores{
		playout: newPlayoutStores(st), engine: st, availability: st, observations: st,
		episodes: st, library: st, collections: st, networks: st,
	}
}

// operationsStores is what settings, sign-in, jobs, the guide and notifications reach.
type operationsStores struct {
	settings      store.SettingStore
	users         store.UserStore
	channels      store.ChannelStore
	jobs          store.ScheduledJobStore
	invitations   identitystore.InvitationStore
	recovery      identitystore.PasswordRecoveryStore
	notifications identitystore.NotificationStore
}

func newOperationsStores(st store.Store) operationsStores {
	if st == nil {
		return operationsStores{}
	}
	return operationsStores{
		settings: st, users: st, channels: st, jobs: st,
		invitations: st, recovery: st, notifications: st,
	}
}

// productSource is what a product notification looks up: who follows a reference, and the channel.
type productSource struct {
	identitystore.NotificationStore
	store.ChannelStore
}

// metricsSource is what the metrics recorder samples.
type metricsSource struct {
	store.CountStore
	store.TableRowStore
}

// recoveryAccounts is who password recovery looks up: the account and where to reach it.
type recoveryAccounts interface {
	GetUserByName(ctx context.Context, name string) (identitystore.User, error)
	GetContactAddresses(ctx context.Context, userID string) (contact.Set, error)
}

// recoverySource is what password recovery reads: its own tokens and those accounts.
type recoverySource struct {
	identitystore.PasswordRecoveryStore
	recoveryAccounts
}

// foundationStores is what boot reaches: settings, secrets, diagnostics and the language model.
type foundationStores struct {
	present       bool
	counts        store.CountStore
	rows          store.TableRowStore
	interactive   store.InteractiveOperationStore
	holidays      holidayvocab.Lister
	settings      store.SettingStore
	dataKeys      secretstore.DataKeyStore
	diagnostics   store.DiagnosticStore
	clientCrashes store.ClientCrashStore
	activity      store.ActivityStore
}

func newFoundationStores(st store.Store) foundationStores {
	if st == nil {
		return foundationStores{}
	}
	return foundationStores{
		present: true, counts: st, rows: st, interactive: st, holidays: st, settings: st, dataKeys: st,
		diagnostics: st, clientCrashes: st, activity: st,
	}
}

// artworkStores is what the image jobs read and write.
type artworkStores struct {
	images clipstore.ImageStore
	clips  store.ClipStore
}

func newArtworkStores(st store.Store) artworkStores {
	if st == nil {
		return artworkStores{}
	}
	return artworkStores{images: st, clips: st}
}

// readyPipelineStore is the ingest pipeline's table. filler.NewPipeline finds terminal readiness
// by asserting on the value it is given, so the role names it for the compiler to check.
type readyPipelineStore interface {
	filler.PipelineStore
	filler.ReadyRepository
}

// curatedStores is what offering the curated sources writes.
type curatedStores struct {
	present bool
	sources records.FillerSourceStore
}

func newCuratedStores(st records.FillerSourceStore) curatedStores {
	if st == nil {
		return curatedStores{}
	}
	return curatedStores{present: true, sources: st}
}

// syncerStores is what the catalog sync reaches.
type syncerStores struct {
	sources   records.FillerSourceStore
	sync      storeadapter.SyncStore
	manifests filler.AcquisitionManifestStore
	inferior  filler.InferiorCopyStore
	letGo     filler.LetGoStore
}

// syncerSource is what newSyncerStores fills the sync's roles from.
type syncerSource interface {
	records.FillerSourceStore
	storeadapter.SyncStore
	filler.AcquisitionManifestStore
	filler.InferiorCopyStore
	filler.LetGoStore
}

func newSyncerStores(st syncerSource) syncerStores {
	if st == nil {
		return syncerStores{}
	}
	return syncerStores{sources: st, sync: st, manifests: st, inferior: st, letGo: st}
}

// splitterStores is what the compilation splitter reaches.
type splitterStores struct {
	split storeadapter.SplitStore
}

func newSplitterStores(st storeadapter.SplitStore) splitterStores {
	if st == nil {
		return splitterStores{}
	}
	return splitterStores{split: st}
}

// pipelineStores is what the ingest pipeline and its rungs reach.
type pipelineStores struct {
	pipeline      readyPipelineStore
	pipelineClips storeadapter.PipelineClipStore
	split         storeadapter.SplitStore
	airing        storeadapter.AiringStore
	rewind        storeadapter.RewindStore
	defects       storeadapter.DefectStore
	language      storeadapter.LanguageStore
	transcribe    storeadapter.TranscribeStore
	vision        storeadapter.VisionStore
	taxa          splitstage.TaxaLister
}

// pipelineSource is what newPipelineStores fills the pipeline's roles from.
type pipelineSource interface {
	readyPipelineStore
	storeadapter.PipelineClipStore
	storeadapter.SplitStore
	storeadapter.AiringStore
	storeadapter.RewindStore
	storeadapter.DefectStore
	storeadapter.LanguageStore
	storeadapter.TranscribeStore
	storeadapter.VisionStore
	splitstage.TaxaLister
}

func newPipelineStores(st pipelineSource) pipelineStores {
	if st == nil {
		return pipelineStores{}
	}
	return pipelineStores{
		pipeline: st, pipelineClips: st, split: st, airing: st, rewind: st, defects: st,
		language: st, transcribe: st, vision: st, taxa: st,
	}
}

// podStores is what pod assembly reads.
type podStores struct {
	breaks  store.FillerBreakStore
	clips   store.ClipStore
	airings store.AiringStore
	// turnover reads the worn clips a Tunarr channel's list takes last.
	turnover pod.TurnoverReader
}

func newPodStores(st records.Combined) podStores {
	if st == nil {
		return podStores{}
	}
	return podStores{breaks: st, clips: st, airings: st, turnover: operator.NewTurnover(st)}
}

// databaseHandle is what boot and operations need from the database itself rather than from a role.
type databaseHandle struct {
	// open is false without a store; the rest are then zero.
	open    bool
	dialect storedb.Dialect
	// writer writes a backup file; nil for a backend Loomarr does not back up.
	writer interface {
		WriteBackup(ctx context.Context, dir string) (store.BackupFile, error)
	}
	// streamer streams a SQLite backup to a download; nil otherwise.
	streamer interface {
		StreamBackup(ctx context.Context, w io.Writer) error
	}
	// pool is the connection pool the job queue runs on.
	pool *sql.DB
	// sqlitePath is the database file, empty for a backend with none.
	sqlitePath string
}

func databaseOf(st store.Store) databaseHandle {
	if st == nil {
		return databaseHandle{}
	}
	return databaseHandle{
		open: true, dialect: store.DialectOf(st), writer: store.BackupWriter(st),
		streamer: store.SQLiteBackuper(st), pool: store.PoolOf(st), sqlitePath: store.SQLitePath(st),
	}
}

// invalidationHandle is the whole store, which only the PostgreSQL invalidation listener needs: it
// opens its own connection from the store's handle.
type invalidationHandle = store.Store

// invalidationsOf is the handle for a backend that publishes invalidations, nil otherwise.
func invalidationsOf(st store.Store) invalidationHandle {
	if st == nil || !store.PublishesInvalidations(store.DialectOf(st)) {
		return nil
	}
	return st
}

// approvalStores is what the approval builder hands on.
type approvalStores struct {
	binder       approval.Store
	approver     accept.ApproveStore
	observations quality.ObservationRecorder
	library      librarystore.LibraryTitleReader
}

func newApprovalStores(st store.Store) approvalStores {
	if st == nil {
		return approvalStores{}
	}
	return approvalStores{binder: st, approver: st, observations: st, library: st}
}

type provisioningStores struct {
	titles       store.TitleStore
	library      librarystore.LibraryTitleReader
	observations quality.ObservationRecorder
	housekeeping housekeeping.Store
	// tidy compacts the database; nil for a backend that needs none.
	tidy func(context.Context) (freedBytes int64, err error)
}

// Housekeeping purges filler records too, so this one is filled from the filler extension.
func newProvisioningStores(st records.Combined) provisioningStores {
	if st == nil {
		return provisioningStores{}
	}
	roles := provisioningStores{titles: st, library: st, observations: st, housekeeping: st}
	if tidier := store.DatabaseTidier(st); tidier != nil {
		roles.tidy = tidier.Tidy
	}
	return roles
}
