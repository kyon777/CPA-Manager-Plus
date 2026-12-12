package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/model"
	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/modelprice"
	sqliterepo "github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/sqlite"
)

const priceProposalKey = "model_price_proposal_v1"

var ErrPriceRevision = errors.New("model price configuration changed; reload before saving")

// Prices always means active. Only the configuration editor may use Proposal.
type PriceBook struct {
	Prices        map[string]ModelPrice `json:"prices"`
	Proposal      *PriceProposal        `json:"proposal,omitempty"`
	Revision      string                `json:"revision,omitempty"`
	ActiveChanged bool                  `json:"-"`
}

type PriceProposal struct {
	ID        string                `json:"id"`
	Base      string                `json:"base"`
	Status    string                `json:"status"`
	ErrorCode string                `json:"errorCode,omitempty"`
	Models    []string              `json:"models"`
	Prices    map[string]ModelPrice `json:"prices"`
}

func (b PriceBook) EditorPrices() map[string]ModelPrice {
	if b.Proposal != nil {
		return b.Proposal.Prices
	}
	return b.Prices
}

// Include source and manual ownership, not just the monetary revision.
func bookDigest(prices map[string]ModelPrice) (string, error) {
	data, err := json.Marshal(prices)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func (s *Store) priceBookTx(ctx context.Context, tx *sql.Tx) (PriceBook, error) {
	prices, err := s.ModelPrices.LoadAllTx(ctx, tx)
	if err != nil {
		return PriceBook{}, err
	}
	digest, err := bookDigest(prices)
	if err != nil {
		return PriceBook{}, err
	}
	book := PriceBook{Prices: prices, Revision: digest}
	var raw string
	err = tx.QueryRowContext(ctx, "select value from settings where key=?", priceProposalKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return book, nil
	}
	if err != nil {
		return PriceBook{}, err
	}
	var p PriceProposal
	if err = json.Unmarshal([]byte(raw), &p); err != nil {
		return PriceBook{}, err
	}
	if p.ID == "" || p.Prices == nil || (p.Status != "pending" && p.Status != "failed") {
		return PriceBook{}, errors.New("invalid price proposal")
	}
	if p.Base != digest {
		p.Status = "failed"
		p.ErrorCode = "revision_changed"
	}
	book.Proposal = &p
	book.Revision += ":" + p.ID + ":" + p.Status
	return book, nil
}

func (s *Store) PriceBook(ctx context.Context) (PriceBook, error) {
	if !s.SeparateDerivedEnabled() {
		prices, err := s.LoadModelPrices(ctx)
		return PriceBook{Prices: prices}, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return PriceBook{}, err
	}
	defer tx.Rollback()
	return s.priceBookTx(ctx, tx)
}

func putProposal(ctx context.Context, tx *sql.Tx, p *PriceProposal) error {
	if p == nil {
		_, err := tx.ExecContext(ctx, "delete from settings where key=?", priceProposalKey)
		return err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `insert into settings(key,value,updated_at_ms) values(?,?,?)
 on conflict(key) do update set value=excluded.value,updated_at_ms=excluded.updated_at_ms`, priceProposalKey, string(raw), time.Now().UnixMilli())
	return err
}

func normalizePrice(id string, p ModelPrice) (ModelPrice, error) {
	if err := model.ValidateModelPrice(id, p); err != nil {
		return ModelPrice{}, err
	}
	var err error
	p.ContextTiers, err = model.NormalizeModelPriceContextTiers(p.ContextTiers)
	if err != nil {
		return ModelPrice{}, err
	}
	p.ServiceTiers, err = model.NormalizeModelPriceServiceTiers(p.ServiceTiers)
	return p, err
}

// For a mixed save, activate only rows with unchanged bucket boundaries.
// A proposal contains the entire editable book, including pending deletions.
func (s *Store) SavePriceBook(ctx context.Context, input map[string]ModelPrice, syncOnly bool, expected string) (PriceBook, ModelPriceSyncResult, error) {
	var result ModelPriceSyncResult
	if !s.SeparateDerivedEnabled() {
		return PriceBook{}, result, errors.New("separate pricing is disabled")
	}
	if !syncOnly && input == nil {
		return PriceBook{}, result, errors.New("prices are required")
	}
	// Prepare the candidate without any writer lock. The transaction below
	// rechecks this exact revision, including any pending edits.
	book, err := s.PriceBook(ctx)
	if err != nil {
		return PriceBook{}, result, err
	}
	if expected != "" && expected != book.Revision {
		return PriceBook{}, result, ErrPriceRevision
	}
	if book.Proposal != nil && !syncOnly && expected == "" {
		return PriceBook{}, result, ErrPriceRevision
	}
	if book.Proposal != nil && book.Proposal.ErrorCode == "revision_changed" && (syncOnly || !reflect.DeepEqual(book.Prices, input)) {
		return PriceBook{}, result, ErrPriceRevision
	}
	candidate := make(map[string]ModelPrice, len(input))
	if syncOnly {
		candidate = maps.Clone(book.EditorPrices())
	}
	now := time.Now().UnixMilli()
	for id, price := range input {
		p, err := normalizePrice(id, price)
		if err != nil {
			if syncOnly {
				result.Skipped++
				continue
			}
			return PriceBook{}, result, err
		}
		current, exists := book.EditorPrices()[id]
		if syncOnly {
			// A pending manual deletion must not be undone by a delayed sync.
			prior, active := book.Prices[id]
			if strings.EqualFold(strings.TrimSpace(current.Source), "manual") || strings.EqualFold(strings.TrimSpace(prior.Source), "manual") || (!exists && active) {
				result.Preserved = append(result.Preserved, id)
				continue
			}
			if p.Source == "" {
				p.Source = "sync"
			}
			if p.SourceModelID == "" {
				p.SourceModelID = id
			}
			p.SyncedAtMS = &now
			result.Imported++
		}
		p.UpdatedAtMS = current.UpdatedAtMS
		if !exists || !reflect.DeepEqual(p, current) {
			p.UpdatedAtMS = now
		}
		candidate[id] = p
	}
	sort.Strings(result.Preserved)
	if syncOnly && result.Imported == 0 {
		return book, result, nil
	}
	changed := model.StructurallyChangedModelPriceKeys(book.Prices, candidate)
	active := maps.Clone(candidate)
	for _, id := range changed {
		if prior, ok := book.Prices[id]; ok {
			active[id] = prior
		} else {
			delete(active, id)
		}
	}
	writeActive := !reflect.DeepEqual(active, book.Prices)
	// A catalog refresh can update timestamps/metadata without affecting a
	// single rate. Draft and metadata writes don't invalidate billing reads.
	publish := writeActive && model.ModelPriceValueRevision(active) != model.ModelPriceValueRevision(book.Prices)
	var proposal *PriceProposal
	if len(changed) > 0 {
		base, err := bookDigest(active)
		if err != nil {
			return PriceBook{}, result, err
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return PriceBook{}, result, err
		}
		proposal = &PriceProposal{ID: hex.EncodeToString(id[:]), Base: base, Status: "pending", Prices: candidate, Models: changed}
		// An unrelated rate edit must not silently retry a failed configuration.
		// Resubmitting the unchanged book explicitly is the editor's retry action.
		if old := book.Proposal; old != nil && old.Status == "failed" && writeActive && reflect.DeepEqual(old.Models, changed) {
			same := true
			for _, key := range changed {
				prev, was := old.Prices[key]
				next, has := candidate[key]
				if was != has || !reflect.DeepEqual(prev, next) {
					same = false
					break
				}
			}
			if same {
				proposal.Status = old.Status
				proposal.ErrorCode = old.ErrorCode
			}
		}
	}
	if publish {
		s.modelPricesMu.Lock()
		defer s.modelPricesMu.Unlock()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return PriceBook{}, result, err
	}
	defer tx.Rollback()
	latest, err := s.priceBookTx(ctx, tx)
	if err != nil {
		return PriceBook{}, result, err
	}
	if latest.Revision != book.Revision {
		return PriceBook{}, result, ErrPriceRevision
	}
	if writeActive {
		if err := modelprice.WriteValidatedBookTx(ctx, tx, active); err != nil {
			return PriceBook{}, result, err
		}
	}
	if err := putProposal(ctx, tx, proposal); err != nil {
		return PriceBook{}, result, err
	}
	saved, err := s.priceBookTx(ctx, tx)
	if err != nil {
		return PriceBook{}, result, err
	}
	saved.ActiveChanged = publish
	if err := tx.Commit(); err != nil {
		return PriceBook{}, result, err
	}
	return saved, result, nil
}

// No event rows or per-account aggregates are touched by this guard. Archive
// deletion advances the run counters in the same transaction as its raw deletes.
func priceSourceFence(ctx context.Context, tx *sql.Tx) (string, int64, error) {
	// Normal live traffic can advance coverage even while files are hashed.
	// Only the portion that could cover deleted rows matters. A clear,
	// schema change, or loss of retained coverage still invalidates the proof.
	var epoch, projection string
	err := tx.QueryRowContext(ctx, `select source_epoch,coalesce((
        select json_array(schema_version,structure_revision,status='clearing',
            min(coverage_event_id,coalesce((select max(last_deleted_event_id)
                from usage_archive_runs where deleted_event_count>0),0)))
        from usage_monitoring_rollup_state where rollup_name='projection_v1'),'')
        from usage_source_identity where singleton=1`).Scan(&epoch, &projection)
	if err != nil {
		return "", 0, err
	}
	rows, err := tx.QueryContext(ctx, `select id,deleted_event_count,last_deleted_event_id,updated_at_ms,status
 from usage_archive_runs where deleted_event_count>0 order by id`)
	if err != nil {
		return "", 0, err
	}
	defer rows.Close()
	hash := sha256.New()
	fmt.Fprintf(hash, "%q:%q", epoch, projection)
	var total int64
	for rows.Next() {
		var id, status string
		var n, last, at int64
		if err := rows.Scan(&id, &n, &last, &at, &status); err != nil {
			return "", 0, err
		}
		fmt.Fprintf(hash, "/%q:%d:%d:%d:%q", id, n, last, at, status)
		total += n
	}
	return hex.EncodeToString(hash.Sum(nil)), total, rows.Err()
}

type checkedPriceProposal struct {
	revision string
	fence    string
	failure  string
}

// Verification runs without the price mutex and without a writer lease. A
// separate pricing generation replays every event, so there is no reason to
// scan all live model names or restamp the primary stats/pricing tables.
func (s *Store) ValidatePriceProposal(ctx context.Context) (*checkedPriceProposal, error) {
	if !s.SeparateDerivedEnabled() {
		return nil, nil
	}
	var pending int
	if err := s.db.QueryRowContext(ctx, `select exists(select 1 from settings where key=? and json_extract(value,'$.status')='pending')`, priceProposalKey).Scan(&pending); err != nil || pending == 0 {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	book, err := s.priceBookTx(ctx, tx)
	if err != nil || book.Proposal == nil || book.Proposal.Status != "pending" {
		return nil, err
	}
	fence, total, err := priceSourceFence(ctx, tx)
	if err != nil {
		return nil, err
	}
	check := &checkedPriceProposal{revision: book.Revision, fence: fence}
	if err := tx.Rollback(); err != nil {
		return nil, err
	}
	runtime := s.separateRuntime()
	if runtime == nil {
		check.failure = "derived_unavailable"
		return check, nil
	}
	if err := runtime.verifyPricingHistory(ctx, total); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, errPriceHistoryIncomplete) {
			check.failure = "history_incomplete"
			return check, nil
		}
		return nil, err
	}
	return check, nil
}

func (s *Store) CommitPriceProposal(ctx context.Context, check *checkedPriceProposal) (bool, error) {
	if check == nil {
		return false, nil
	}
	// Limit the time spent waiting for the ingestion queue under the price lock.
	// A failed validation only updates the proposal, not the active price book.
	if check.failure == "" {
		s.modelPricesMu.Lock()
		defer s.modelPricesMu.Unlock()
	}
	leaseCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	lease, err := sqliterepo.CoordinatorFor(s.db).Acquire(leaseCtx, sqliterepo.WritePriorityBackground)
	if err != nil {
		return false, err
	}
	defer lease.Release()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	book, err := s.priceBookTx(ctx, tx)
	if err != nil || book.Revision != check.revision || book.Proposal == nil || book.Proposal.Status != "pending" {
		return false, err
	}
	fence, _, err := priceSourceFence(ctx, tx)
	if err != nil || fence != check.fence {
		return false, err
	}
	if check.failure != "" {
		book.Proposal.Status = "failed"
		book.Proposal.ErrorCode = check.failure
		if err := putProposal(ctx, tx, book.Proposal); err != nil {
			return false, err
		}
		return false, tx.Commit()
	}
	for id, p := range book.Proposal.Prices {
		if err := model.ValidateModelPrice(id, p); err != nil {
			return false, err
		}
	}
	if err := modelprice.WriteValidatedBookTx(ctx, tx, book.Proposal.Prices); err != nil {
		return false, err
	}
	if err := putProposal(ctx, tx, nil); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
