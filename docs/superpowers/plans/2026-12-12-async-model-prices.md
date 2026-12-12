# Async model price activation — implementation plan

Goal: remove historical scans from HTTP price writes in separate-derived CPAM. No Core changes, price changes on production data, database migrations or deployment as part of development.

1. In internal/store, test saving a candidate and reopening SQLite, mixed rate/structural edits, stale commits, failed archive checks and simultaneous writes. In internal/service/modelprice, test a synthetic catalog, manual overrides and notification timing. Run go test ./internal/store ./internal/service/modelprice -run AsyncPrice.
2. Reuse validated model_prices table writes inside a caller's short transaction. Persist a single versioned proposal in settings. Active and proposed books have distinct response fields. Full-book PUT checks the editor revision. Sync merges onto the latest editor state under the write transaction; never replace manual sources.
3. Add a single cancellable worker to cmd/cpa-manager-plus. Verify the retained projection and archive replay source using read-only access, outside the price mutex and writer. Recheck the proposal, base price and archive state before committing; a newer proposal wins. Failed checks keep the old book, expose a safe failure code and allow resubmission or discard. Restart resumes pending jobs. Only committed active changes notify the existing derived engine. Preserve primary-mode synchronous behavior.
4. In apps/web, test and implement a price-page-only draft view. Show pending/failed models, retry/discard and poll only pending saves. Other consumers use active prices. Re-run the model price page, hook, API tests and TypeScript.
5. Run Linux tests, check the diff, record the private merge constraints in docs/LO-CPAM-CUSTOM-MEMORY.md and commit on the isolated branch.
