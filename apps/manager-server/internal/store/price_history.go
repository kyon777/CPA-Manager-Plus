package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/derivedstore"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagepricing"
)

var errPriceHistoryIncomplete = errors.New("price replay source is incomplete")

func (r *separateDerivedRuntime) verifyPricingHistory(ctx context.Context, expected int64) error {
	// This pool is opened with mode=ro and query_only. Close its snapshot before
	// hashing verified segments so a long archive check cannot pin the WAL.
	tx, err := r.sourceDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = usagepricing.VerifyRetainedPricingRebuildSourceTx(ctx, tx); err != nil {
		if errors.Is(err, usagepricing.ErrRetainedPricingHistoryIncomplete) {
			return errPriceHistoryIncomplete
		}
		return err
	}
	if err = tx.Rollback(); err != nil {
		return err
	}
	err = derivedstore.VerifyPricingArchives(ctx, r.sourceDB, r.archiveDir, expected)
	if errors.Is(err, derivedstore.ErrArchiveIntegrity) {
		return errPriceHistoryIncomplete
	}
	return err
}
