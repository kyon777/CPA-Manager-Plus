package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

func openPriceTestStore(t *testing.T, path string) *Store {
	t.Helper()
	db, err := sqliterepo.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	st := New(db)
	t.Cleanup(func() { _ = st.Close() })
	if err = st.ConfigureDerivedStorage(context.Background(), config.Config{DBPath: path, DerivedStorageMode: config.DerivedStorageSeparate, DerivedDBPath: path + ".derived", UsageArchiveDir: path + ".archives"}); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAsyncPriceMixedRestartAndRejectStale(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	st := openPriceTestStore(t, path)
	if err := st.SaveModelPrices(ctx, map[string]ModelPrice{"old": {Prompt: 1}, "deleted": {Prompt: 8}}); err != nil {
		t.Fatal(err)
	}
	before, err := st.PriceBook(ctx)
	if err != nil {
		t.Fatal(err)
	}
	v, _, err := st.SavePriceBook(ctx, map[string]ModelPrice{"old": {Prompt: 2}, "new": {Prompt: 4}}, false, before.Revision)
	if err != nil || v.Proposal == nil || v.Prices["old"].Prompt != 2 || v.Prices["deleted"].Prompt != 8 || len(v.Prices) != 2 {
		t.Fatalf("mixed save: %#v %v", v, err)
	}
	stale, err := st.ValidatePriceProposal(ctx)
	if err != nil || stale == nil {
		t.Fatalf("validate: %v", err)
	}
	if _, _, err = st.SavePriceBook(ctx, map[string]ModelPrice{}, false, before.Revision); !errors.Is(err, ErrPriceRevision) {
		t.Fatalf("stale editor: %v", err)
	}
	v2, _, err := st.SavePriceBook(ctx, map[string]ModelPrice{"old": {Prompt: 3}, "new": {Prompt: 7}}, false, v.Revision)
	if err != nil || v2.Proposal == nil {
		t.Fatal(err)
	}
	if ok, err := st.CommitPriceProposal(ctx, stale); err != nil || ok {
		t.Fatalf("obsolete activation: %v %v", ok, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = openPriceTestStore(t, path)
	resume, err := st.ValidatePriceProposal(ctx)
	if err != nil || resume == nil {
		t.Fatalf("resume: %v", err)
	}
	if ok, err := st.CommitPriceProposal(ctx, resume); err != nil || !ok {
		t.Fatalf("commit: %v %v", ok, err)
	}
	applied, err := st.PriceBook(ctx)
	if err != nil || applied.Proposal != nil || applied.Prices["old"].Prompt != 3 || applied.Prices["new"].Prompt != 7 || len(applied.Prices) != 2 {
		t.Fatalf("final book: %#v %v", applied, err)
	}
	if ok, err := st.CommitPriceProposal(ctx, resume); err != nil || ok {
		t.Fatal("duplicated activation")
	}
	rates := applied.Prices
	rates["new"] = ModelPrice{Prompt: 9, CacheRead: 0.02}
	v3, _, err := st.SavePriceBook(ctx, rates, false, applied.Revision)
	if err != nil || v3.Proposal != nil || v3.Prices["new"].CacheRead != 0.02 {
		t.Fatalf("rate-only: %#v %v", v3, err)
	}
	rates["new"] = ModelPrice{Prompt: 11, ContextTiers: []model.ModelPriceContextTier{{ThresholdTokens: 100, Prompt: 2, PromptConfigured: true}}}
	v4, _, err := st.SavePriceBook(ctx, rates, false, v3.Revision)
	if err != nil || v4.Proposal == nil || v4.Prices["new"].Prompt != 9 {
		t.Fatalf("threshold must wait: %#v %v", v4, err)
	}
}

func TestAsyncPriceArchiveFailureDoesNotActivate(t *testing.T) {
	ctx := context.Background()
	st := openPriceTestStore(t, filepath.Join(t.TempDir(), "usage.sqlite"))
	v, _, err := st.SavePriceBook(ctx, map[string]ModelPrice{"new": {Prompt: 4}}, false, "")
	if err != nil || v.Proposal == nil {
		t.Fatal(err)
	}
	verified, err := st.ValidatePriceProposal(ctx)
	if err != nil || verified == nil {
		t.Fatal(err)
	}
	if _, err = st.db.Exec(`insert into usage_archive_runs(id,schema_version,format,status,cutoff_timestamp_ms,target_event_id,event_count,estimated_bytes,deleted_event_count,created_at_ms,updated_at_ms) values('new',1,'gzip-jsonl-v1','completed',100,1,1,100,1,1,1)`); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.CommitPriceProposal(ctx, verified); err != nil || ok {
		t.Fatalf("archive changed: %v %v", ok, err)
	}
	failed, err := st.ValidatePriceProposal(ctx)
	if err != nil || failed == nil {
		t.Fatalf("validation failed to record result: %v", err)
	}
	if ok, err := st.CommitPriceProposal(ctx, failed); err != nil || ok {
		t.Fatalf("invalid source activated: %v %v", ok, err)
	}
	saved, err := st.PriceBook(ctx)
	if err != nil || len(saved.Prices) != 0 || saved.Proposal == nil || saved.Proposal.Status != "failed" || saved.Proposal.Prices["new"].Prompt != 4 {
		t.Fatalf("missing blocked proposal %#v %v", saved, err)
	}
}

func TestAsyncPriceValidationDoesNotReserveWriter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st := openPriceTestStore(t, filepath.Join(t.TempDir(), "usage.sqlite"))
	_, _, err := st.SavePriceBook(ctx, map[string]ModelPrice{"new": {Prompt: 1}}, false, "")
	if err != nil {
		t.Fatal(err)
	}
	writer, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err = writer.ExecContext(ctx, `insert into settings(key,value,updated_at_ms) values('other','test',1)`); err != nil {
		t.Fatal(err)
	}
	if work, err := st.ValidatePriceProposal(ctx); err != nil || work == nil {
		t.Fatalf("read-only validation blocked: %v", err)
	}
}

func TestAsyncPriceStructuralSaveDoesNotWaitForDashboard(t *testing.T) {
	st := openPriceTestStore(t, filepath.Join(t.TempDir(), "usage.sqlite"))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	if err := st.WithModelPriceSnapshot(func() error {
		go func() {
			defer close(done)
			book, _, err := st.SavePriceBook(ctx, map[string]ModelPrice{"new": {Prompt: 1}}, false, "")
			if err == nil && (book.Proposal == nil || len(book.Prices) != 0) {
				err = errors.New("expected a pending price and no active change")
			}
			done <- err
		}()
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}); err != nil {
		<-done
		t.Fatalf("waiting for the ongoing dashboard read: %v", err)
	}
}

func TestAsyncPriceLiveTailDoesNotInvalidateArchiveCheck(t *testing.T) {
	ctx := context.Background()
	st := openPriceTestStore(t, filepath.Join(t.TempDir(), "usage.sqlite"))
	if _, _, err := st.SavePriceBook(ctx, map[string]ModelPrice{"new": {Prompt: 4}}, false, ""); err != nil {
		t.Fatal(err)
	}
	checked, err := st.ValidatePriceProposal(ctx)
	if err != nil || checked == nil {
		t.Fatal(err)
	}
	result, err := st.db.Exec("update usage_monitoring_rollup_state set coverage_event_id=coverage_event_id+1, updated_at_ms=updated_at_ms+1 where rollup_name='projection_v1'")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := result.RowsAffected(); n != 1 {
		t.Fatal("missing projection fixture")
	}
	if applied, err := st.CommitPriceProposal(ctx, checked); err != nil || !applied {
		t.Fatalf("ordinary live tail change invalidated saved price: %v", err)
	}
}
