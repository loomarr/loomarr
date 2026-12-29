package records

import (
	"context"
	"sync"
	"testing"

	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/platform/store/identitystore"
	"github.com/loomarr/loomarr/internal/platform/store/storetest"
)

// NewStoreFunc builds a fresh, migrated, empty extended store for one test. Like the core suite's,
// it hides the backend, so every assertion below runs identically on SQLite and Postgres.
type NewStoreFunc func(t *testing.T) Combined

// saveMembers saves a member for each id. A pull's decided_by is a foreign key to users (#2793), so
// a name that is no member reads back as no one.
func saveMembers(t *testing.T, s Combined, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if err := s.UpsertUser(context.Background(), identitystore.User{ID: id, Name: id, Role: identitystore.RoleMember}); err != nil {
			t.Fatalf("save member %s: %v", id, err)
		}
	}
}

// RunConformance is the filler half of the store conformance suite (AGENTS.md: one suite, two
// backends). It runs against the extended store the app holds, so clip-catalog assertions whose
// methods still live in the core store run here too, beside the filler state they share tables
// with (#1747).
func RunConformance(t *testing.T, newStore NewStoreFunc) {
	t.Run("Filler", func(t *testing.T) {
		t.Run("ClipRoundTripAndFilters", func(t *testing.T) { testClipFilters(t, newStore) })
		t.Run("ClipTagsAndPrune", func(t *testing.T) { testClipTagsAndPrune(t, newStore) })
		t.Run("ClipNeedsDetailsAgreesWithSQL", func(t *testing.T) { testClipNeedsDetailsAgreesWithSQL(t, newStore) })
		t.Run("ClipNameSearch", func(t *testing.T) { testClipNameSearch(t, newStore) })
		t.Run("ClipPlayCounters", func(t *testing.T) { testClipPlayCounters(t, newStore) })
		t.Run("ClipExposureRotation", func(t *testing.T) { testClipExposureRotation(t, newStore) })
		t.Run("ClipKeyIsHashNotPath", func(t *testing.T) { testClipKeyIsHashNotPath(t, newStore) })
		t.Run("OperatorClipEditIsAtomic", func(t *testing.T) { testOperatorClipEdit(t, newStore) })
		t.Run("ClipIdentityReplacement", func(t *testing.T) { testClipIdentityReplacement(t, newStore) })
		t.Run("ReadyClipIdentityReplacement", func(t *testing.T) { testReadyClipIdentityReplacement(t, newStore) })
		t.Run("AiringClipReplacement", func(t *testing.T) { testAiringClipReplacement(t, newStore) })
		t.Run("ConditioningPublicationCommit", func(t *testing.T) { testConditioningPublicationCommit(t, newStore) })
		t.Run("ConditioningPublicationFailsClosed", func(t *testing.T) {
			testConditioningPublicationFailsClosed(t, newStore)
		})
		t.Run("ClipIdentityReplacementSameHash", func(t *testing.T) { testClipIdentityReplacementSameHash(t, newStore) })
		t.Run("ClipFingerprintCache", func(t *testing.T) { testClipFingerprintCache(t, newStore) })
		t.Run("CreativeIdentityMerge", func(t *testing.T) { testCreativeIdentityMerge(t, newStore) })
		t.Run("ClipDefects", func(t *testing.T) { testClipDefects(t, newStore) })
		t.Run("CuratedSourceOffers", func(t *testing.T) { testCuratedSourceOffers(t, newStore) })
		t.Run("DefectiveCopyRetirement", func(t *testing.T) { testDefectiveCopyRetirement(t, newStore) })
		t.Run("RetiredCopies", func(t *testing.T) { testRetiredCopies(t, newStore) })
		t.Run("LocalCuratedSources", func(t *testing.T) { testLocalCuratedSources(t, newStore) })
		t.Run("SuitedCuratedSources", func(t *testing.T) { testSuitedCuratedSources(t, newStore) })
		t.Run("ClipCounts", func(t *testing.T) { testClipCounts(t, newStore) })
		t.Run("ClipLicense", func(t *testing.T) { testClipLicense(t, newStore) })
		t.Run("ClipNameSource", func(t *testing.T) { testClipNameSource(t, newStore) })
		t.Run("ClipHeldLifecycle", func(t *testing.T) { testClipHeld(t, newStore) })
		t.Run("ClipPaging", func(t *testing.T) { testClipPaging(t, newStore) })
		t.Run("ClipSearchWidened", func(t *testing.T) { testClipSearchWidened(t, newStore) })
		t.Run("ClipTopLevelOnly", func(t *testing.T) { testClipTopLevelOnly(t, newStore) })
		t.Run("ClipCreatedAt", func(t *testing.T) { testClipCreatedAt(t, newStore) })
		t.Run("ClipAirWindow", func(t *testing.T) { testClipAirWindow(t, newStore) })
		t.Run("FillerProgressiveEnrichment", func(t *testing.T) { testFillerProgressiveEnrichment(t, newStore) })
		t.Run("AudienceBacking", func(t *testing.T) { testAudienceBacking(t, newStore) })
		t.Run("VisionRespectsStrongerEvidence", func(t *testing.T) { testVisionRespectsStrongerEvidence(t, newStore) })
		t.Run("FillerEnrichmentCandidateSelection", func(t *testing.T) { testFillerEnrichmentCandidateSelection(t, newStore) })
		t.Run("OptInKindProjection", func(t *testing.T) { testOptInKindProjection(t, newStore) })
		t.Run("FillerContextResearch", func(t *testing.T) { testFillerContextResearch(t, newStore) })
		t.Run("FillerEraObservation", func(t *testing.T) { testFillerEraObservation(t, newStore) })
		t.Run("SettledGeographyClips", func(t *testing.T) { testSettledGeographyClips(t, newStore) })
		t.Run("FillerResearchWebUsage", func(t *testing.T) { testFillerResearchWebUsage(t, newStore) })
		t.Run("CompositeLineage", func(t *testing.T) { testCompositeLineage(t, newStore) })
		t.Run("SplitConfirmationAtomic", func(t *testing.T) { testSplitConfirmationAtomic(t, newStore) })
		t.Run("SplitConfirmationRequiresItsParentState", func(t *testing.T) {
			testSplitConfirmationRequiresItsParentState(t, newStore)
		})
		t.Run("SplitConfirmationRefusesFiledParent", func(t *testing.T) {
			testSplitConfirmationRefusesFiledParent(t, newStore)
		})
		t.Run("SplitProposalClaimFencesConfirmers", func(t *testing.T) {
			testSplitProposalClaimFencesConfirmers(t, newStore)
		})
		t.Run("FillerSourceRegistry", func(t *testing.T) { testFillerSources(t, newStore) })
		t.Run("ChangeFillerSource", func(t *testing.T) { testChangeFillerSource(t, newStore) })
		t.Run("FillerSourceWaiting", func(t *testing.T) { testFillerSourceWaiting(t, newStore) })
		t.Run("FillerProviderPolicy", func(t *testing.T) { testFillerProviderPolicy(t, newStore) })
		t.Run("SeededDefaultSources", func(t *testing.T) { testSeededDefaultSources(t, newStore) })
		t.Run("FillerPulls", func(t *testing.T) { testFillerPulls(t, newStore) })
		t.Run("FillerAcquisitionRuns", func(t *testing.T) { testFillerAcquisitionRuns(t, newStore) })
		t.Run("FillerAcquisitionArtifacts", func(t *testing.T) { testFillerAcquisitionArtifacts(t, newStore) })
		t.Run("FillerAcquisitionClipsOnTheWay", func(t *testing.T) { testClipsOnTheWay(t, newStore) })
		t.Run("FillerPullCommit", func(t *testing.T) { testFillerPullCommit(t, newStore) })
		t.Run("FillerAcquisitionRepairSummary", func(t *testing.T) { testFillerAcquisitionRepairSummary(t, newStore) })
		t.Run("InteractiveOperations", func(t *testing.T) { testInteractiveOperations(t, newStore) })
		t.Run("FillerInferenceAccountingAndBudgets", func(t *testing.T) { testFillerInferenceAccountingAndBudgets(t, newStore) })
		t.Run("FillerRetention", func(t *testing.T) { testFillerRetention(t, newStore) })
		t.Run("AcquisitionRunOutlivesItsSource", func(t *testing.T) { testAcquisitionRunOutlivesItsSource(t, newStore) })
		t.Run("ClipPipelineForgetsAMissingRun", func(t *testing.T) { testClipPipelineForgetsAMissingRun(t, newStore) })
		t.Run("FillerDownloadFailures", func(t *testing.T) { testFillerDownloadFailures(t, newStore) })
		t.Run("FillerRetentionEmptyCatalog", func(t *testing.T) { testFillerRetentionEmptyCatalog(t, newStore) })
		t.Run("FillerStructureWindowCallLedger", func(t *testing.T) { testFillerStructureWindowCallLedger(t, newStore) })
		t.Run("FillerStructureWindowCallLedgerRetry", func(t *testing.T) { testFillerStructureWindowCallLedgerRetry(t, newStore) })
		t.Run("FillerHeldClipUpsertAndCompositeRelease", func(t *testing.T) { testFillerHeldClipUpsertAndCompositeRelease(t, newStore) })
		t.Run("FillerTerminalReadyTransaction", func(t *testing.T) { testFillerTerminalReadyTransaction(t, newStore) })
		t.Run("FillerReadyAgain", func(t *testing.T) { testFillerReadyAgain(t, newStore) })
		t.Run("SplitProposals", func(t *testing.T) { testSplitProposals(t, newStore) })
		t.Run("ClipPipelineState", func(t *testing.T) { testClipPipeline(t, newStore) })
		t.Run("ClipPipelineOverview", func(t *testing.T) { testClipPipelineOverview(t, newStore) })
		t.Run("ClipPipelineRetry", func(t *testing.T) { testClipPipelineRetry(t, newStore) })
		t.Run("ClipPipelineRetireRejected", func(t *testing.T) { testClipPipelineRetireRejected(t, newStore) })
		t.Run("ClipPipelineRetireReady", func(t *testing.T) { testClipPipelineRetireReady(t, newStore) })
		t.Run("ClipPipelineIdle", func(t *testing.T) { testClipPipelineIdle(t, newStore) })
		t.Run("ClipTurnover", func(t *testing.T) { testClipTurnover(t, newStore) })
		t.Run("ListedClipsWear", func(t *testing.T) { testListedClipsWear(t, newStore) })
		t.Run("CopiesAreNotFresh", func(t *testing.T) { testCopiesAreNotFresh(t, newStore) })
		t.Run("CountUnplacedArrivals", func(t *testing.T) { testCountUnplacedArrivals(t, newStore) })
		t.Run("RetireWornClip", func(t *testing.T) { testRetireWornClip(t, newStore) })
		t.Run("ListRestedAds", func(t *testing.T) { testListRestedAds(t, newStore) })
		t.Run("ReturningClipWearsAfresh", func(t *testing.T) { testReturningClipWearsAfresh(t, newStore) })
		t.Run("ClipIdentityMergeIdle", func(t *testing.T) { testCreativeIdentityMergeIdle(t, newStore) })
		t.Run("ClipPipelineRetireSettledReel", func(t *testing.T) { testClipPipelineRetireSettledReel(t, newStore) })
		t.Run("ClipPipelineRetireUncutReel", func(t *testing.T) { testClipPipelineRetireUncutReel(t, newStore) })
		t.Run("ClipPipelineReadmit", func(t *testing.T) { testClipPipelineReadmit(t, newStore) })
		t.Run("ClipPipelineFilesMovedMarksTheDownload", func(t *testing.T) { testFilesMovedMarksTheDownload(t, newStore) })
		t.Run("ClipIdentityReplacementOntoLetGoClip", func(t *testing.T) { testClipIdentityReplacementOntoLetGoClip(t, newStore) })
		t.Run("IncomingConveyorCount", func(t *testing.T) { testIncomingConveyorCount(t, newStore) })
		t.Run("Taxonomy", func(t *testing.T) { testTaxonomy(t, newStore) })
		t.Run("CoreTransactionSpansFillerTables", func(t *testing.T) { testCoreTransactionSpansFillerTables(t, newStore) })
	})
}

// reopenURLs remembers the DATABASE_URL each factory store was opened from, so the restart tests
// can open a second pool on the same database without reaching into the core adapter.
var reopenURLs sync.Map // Store -> string

// openExtended is the production open path (fillerstore.Open), recording the URL it used.
func openExtended(ctx context.Context, databaseURL string, autoMigrate bool) (Combined, error) {
	s, err := Open(ctx, databaseURL, autoMigrate)
	if err == nil {
		reopenURLs.Store(s, databaseURL)
	}
	return s, err
}

func reopenURL(t *testing.T, s Combined) string {
	t.Helper()
	url, ok := reopenURLs.Load(s)
	if !ok {
		t.Fatalf("store %T was not opened by the conformance factory", s)
	}
	return url.(string)
}

func checkpointSQLite(s Combined) error {
	_, err := store.HandleOf(s).ExecContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

// TestSQLiteConformance runs the filler suite against SQLite; postgres_test.go runs the same
// suite against Postgres under the integration tag.
func TestSQLiteConformance(t *testing.T) {
	t.Parallel()
	newStore := storetest.SQLiteClones(t, openRecording, checkpointSQLite)
	explain := store.HandleOf(newStore(t))
	t.Cleanup(func() {
		storetest.CheckQueryPlans(t, explain, planRecorder.Statements(), scannedWhole, 150)
	})
	RunConformance(t, newStore)
}
