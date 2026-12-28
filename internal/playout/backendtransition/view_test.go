package backendtransition

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/loomarr/loomarr/internal/platform/store"
	"github.com/loomarr/loomarr/internal/testkit"
)

func TestDurableViewObservesExternalCheckpointWrites(t *testing.T) {
	t.Parallel()
	st := testkit.MigratedSQLiteStore(t)
	ctx := context.Background()
	state, err := Load(ctx, st, BackendTunarr)
	if err != nil {
		t.Fatal(err)
	}
	view := NewDurableView(st)
	if got, err := view.Snapshot(ctx); err != nil || got.ReconcileBackend() != BackendTunarr || !slices.Equal(got.Backends(), []string{BackendTunarr}) {
		t.Fatalf("initial snapshot = (%+v, %v)", got, err)
	}

	state, err = state.MarkPrepared(BackendInternal)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(ctx, st, state); err != nil {
		t.Fatal(err)
	}
	got, err := view.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	assertSnapshot(t, got, BackendTunarr, BackendInternal, true)
	if got.ReconcileBackend() != BackendInternal {
		t.Fatalf("reconcile backend = %q, want internal", got.ReconcileBackend())
	}
	if want := []string{BackendTunarr, BackendInternal}; !slices.Equal(got.Backends(), want) {
		t.Fatalf("backends during the switch = %v, want %v", got.Backends(), want)
	}
}

func TestDurableViewFailsClosedWithoutInitializing(t *testing.T) {
	t.Parallel()
	st := testkit.MigratedSQLiteStore(t)
	view := NewDurableView(st)
	if _, err := view.Snapshot(context.Background()); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("missing snapshot error = %v, want ErrInvalidState", err)
	}
	if _, err := st.GetSetting(context.Background(), CheckpointSettingKey); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing view initialized checkpoint: %v", err)
	}

	if err := st.SetSetting(context.Background(), CheckpointSettingKey, `{`); err != nil {
		t.Fatal(err)
	}
	if _, err := view.Snapshot(context.Background()); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("corrupt snapshot error = %v, want ErrInvalidState", err)
	}
}
