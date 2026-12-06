package qualitystore

import (
	"context"
	"time"

	"github.com/loomarr/loomarr/internal/proposals/quality"
)

// DiscoveryQualityStore is the local privacy-safe quality ledger (§17). It names the quality
// domain's records, so it sits beside the Store that implements it and the aggregate store
// embeds it without importing that domain.
type DiscoveryQualityStore interface {
	PutQualityRunSnapshot(ctx context.Context, snapshot quality.RunSnapshot) error
	RecordQualityObservation(ctx context.Context, observation quality.Observation) error
	MaintainQualityLedger(ctx context.Context, now time.Time) error
	ExportQualityLedger(ctx context.Context, now time.Time) (quality.Export, error)
}
