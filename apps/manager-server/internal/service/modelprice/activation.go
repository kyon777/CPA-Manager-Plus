package modelprice

import (
	"context"
	"log"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/store"
)

func (s *Service) Book(ctx context.Context) (store.PriceBook, error) {
	return s.store.PriceBook(ctx)
}

func (s *Service) SaveBook(ctx context.Context, req UpdateRequest) (store.PriceBook, error) {
	if !s.store.SeparateDerivedEnabled() {
		active, err := s.Replace(ctx, req.Prices)
		return store.PriceBook{Prices: active}, err
	}
	book, _, err := s.store.SavePriceBook(ctx, req.Prices, false, req.Revision)
	if err == nil {
		s.afterSave(book)
	}
	return book, err
}

func (s *Service) afterSave(book store.PriceBook) {
	if book.ActiveChanged {
		s.notifyPricesChanged()
	}
	if book.Proposal != nil && book.Proposal.Status == "pending" {
		select {
		case s.proposalWake <- struct{}{}:
		default:
		}
	}
}

// The durable row is the queue. Wakeups are hints, and one worker owns
// verification, including on process restart. No HTTP context or writer is
// held during archive validation. Only a successful publish wakes derivations.
func (s *Service) RunPriceActivation(ctx context.Context) {
	if !s.store.SeparateDerivedEnabled() {
		return
	}
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		work, err := s.store.ValidatePriceProposal(ctx)
		if err == nil && work != nil {
			var applied bool
			applied, err = s.store.CommitPriceProposal(ctx, work)
			if applied {
				s.notifyPricesChanged()
			}
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("[model-prices] activation deferred (%T); will retry", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.proposalWake:
		case <-tick.C:
		}
	}
}
