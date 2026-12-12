package modelprice

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/config"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/testutil"
)

func separatePriceStore(t *testing.T) *store.Store {
	t.Helper()
	cfg := testutil.NewConfig(t)
	cfg.DerivedDBPath = filepath.Join(cfg.DataDir, "derived.sqlite")
	cfg.DerivedStorageMode = config.DerivedStorageSeparate
	st := testutil.NewStore(t, cfg)
	if err := st.ConfigureDerivedStorage(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAsyncPriceSlowCatalogCannotReplaceNewerSave(t *testing.T) {
	st := separatePriceStore(t)
	started, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = w.Write([]byte(`{"vendor":{"models":{"remote":{"cost":{"input":2,"output":3}}}}}`))
	}))
	defer catalog.Close()
	defer resume()
	url := catalog.URL
	svc := NewMultiSourceWithModelsDev(st, &url, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := svc.Sync(ctx, SyncRequest{Models: []string{"remote"}}); done <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("sync did not start")
	}
	saved, err := svc.SaveBook(ctx, UpdateRequest{Prices: map[string]store.ModelPrice{"manual": {Prompt: 7, Source: "manual"}}})
	if err != nil {
		t.Fatal(err)
	}
	resume()
	if err := <-done; !errors.Is(err, store.ErrPriceRevision) {
		t.Fatalf("delayed sync: %v", err)
	}
	book, err := svc.Book(ctx)
	if err != nil || book.Revision != saved.Revision || len(book.EditorPrices()) != 1 {
		t.Fatalf("saved book changed: %v", err)
	}
}

func TestAsyncPriceWorkerResumesAndNotifiesOnlyAfterCommit(t *testing.T) {
	st := separatePriceStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first := New(st, nil)
	var calls atomic.Int32
	committed := make(chan struct{}, 2)
	notify := func() {
		calls.Add(1)
		select {
		case committed <- struct{}{}:
		default:
		}
	}
	first.SetPricesChangedNotifier(notify)
	saved, err := first.SaveBook(ctx, UpdateRequest{Prices: map[string]store.ModelPrice{"test": {Prompt: 4}}})
	if err != nil || saved.Proposal == nil || calls.Load() != 0 {
		t.Fatalf("premature publish %v: %v", calls.Load(), err)
	}
	// Different service instance: no wakeups inherited from the first one.
	worker := New(st, nil)
	worker.SetPricesChangedNotifier(notify)
	done := make(chan struct{})
	go func() { defer close(done); worker.RunPriceActivation(ctx) }()
	select {
	case <-committed:
	case <-ctx.Done():
		t.Fatal("activation did not resume")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
	book, err := worker.Book(context.Background())
	if err != nil || book.Proposal != nil || book.Prices["test"].Prompt != 4 || calls.Load() != 1 {
		t.Fatalf("incorrect activation %v: %v", calls.Load(), err)
	}
}
