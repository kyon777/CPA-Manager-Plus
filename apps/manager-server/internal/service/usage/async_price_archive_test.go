package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
)

func TestAsyncPriceVerifiedArchiveAndCorruption(t *testing.T) {
	ctx := context.Background()
	cfg := testutil.NewConfig(t)
	st := testutil.NewStore(t, cfg)
	insertArchiveTestEvents(t, st, archiveTestServiceEvents(4))
	cfg.UsageArchiveDir = filepath.Join(t.TempDir(), "archives")
	svc := New(st, WithArchive(ArchiveConfig{Directory: cfg.UsageArchiveDir, SegmentEventLimit: 2, DeleteBatchSize: 1, AggregateReadsEnabled: true}))
	created, err := svc.CreateArchive(ctx, 3500)
	if err != nil {
		t.Fatal(err)
	}
	archived, err := svc.ResumeArchive(ctx, created.Run.ID)
	if err != nil {
		t.Fatal(err)
	}
	catchUpUsageAggregate(t, st)
	if _, err := svc.VerifyArchive(ctx, created.Run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DeleteArchive(ctx, created.Run.ID); err != nil {
		t.Fatal(err)
	}
	cfg.DerivedStorageMode = config.DerivedStorageSeparate
	cfg.DerivedDBPath = filepath.Join(t.TempDir(), "derived.sqlite")
	if err := st.ConfigureDerivedStorage(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	validate := func(want bool) {
		t.Helper()
		checked, err := st.ValidatePriceProposal(ctx)
		if err != nil || checked == nil {
			t.Fatalf("checking saved proposal: %v", err)
		}
		if ok, err := st.CommitPriceProposal(ctx, checked); err != nil || ok != want {
			t.Fatalf("activation=%v, want %v: %v", ok, want, err)
		}
	}
	save := func(prices map[string]store.ModelPrice) {
		t.Helper()
		book, err := st.PriceBook(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.SavePriceBook(ctx, prices, false, book.Revision); err != nil {
			t.Fatal(err)
		}
	}
	save(map[string]store.ModelPrice{"first": {Prompt: 1}})
	validate(true)
	file := filepath.Join(cfg.UsageArchiveDir, archived.Segments[0].FileName)
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	damaged := append([]byte(nil), original...)
	damaged[len(damaged)/2] ^= 1
	if err := os.WriteFile(file, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	save(map[string]store.ModelPrice{"first": {Prompt: 2}, "next": {Prompt: 7}})
	validate(false)
	failed, err := st.PriceBook(ctx)
	if err != nil || failed.Proposal == nil || failed.Proposal.Status != "failed" || failed.Prices["first"].Prompt != 2 || len(failed.Prices) != 1 {
		t.Fatalf("expected failed new price and active rate change: %v", err)
	}
	save(map[string]store.ModelPrice{"first": {Prompt: 3}, "next": {Prompt: 7}})
	saved, err := st.PriceBook(ctx)
	if err != nil || saved.Proposal == nil || saved.Proposal.Status != "failed" || saved.Prices["first"].Prompt != 3 {
		t.Fatalf("unrelated change retried a failed proposal: %v", err)
	}
	if err := os.WriteFile(file, original, 0600); err != nil {
		t.Fatal(err)
	}
	save(saved.Proposal.Prices)
	validate(true)
}
