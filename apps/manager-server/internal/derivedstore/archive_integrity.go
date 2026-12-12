package derivedstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"

	"github.com/seakee/cpa-manager-plus/apps/manager-server/internal/repository/usagearchive"
)

var ErrArchiveIntegrity = errors.New("verified pricing archive is missing or inconsistent")

type archiveSegmentKey struct {
	run string
	seq int
}

type verifiedSegment struct {
	name, checksum, events string
	count, bytes, seen     int64
	used                   bool
	digest                 hash.Hash
}

// VerifyPricingArchives checks the exact compressed bytes attested to by
// VerifyArchive, which already decoded every record before deletion. Reading
// the SQL identity digest also catches a reference moved to the wrong file.
// No database snapshot stays open during file I/O.
func VerifyPricingArchives(ctx context.Context, db *sql.DB, dir string, expected int64) error {
	segments, err := pricingSegments(ctx, db, expected)
	if err != nil || len(segments) == 0 {
		return err
	}
	if dir == "" {
		return ErrArchiveIntegrity
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ErrArchiveIntegrity
	}
	defer root.Close()
	buf := make([]byte, 128*1024)
	for _, seg := range segments {
		if !seg.used {
			continue
		}
		if seg.seen != seg.count || hex.EncodeToString(seg.digest.Sum(nil)) != seg.events {
			return ErrArchiveIntegrity
		}
		if err := verifySegmentFile(ctx, root, seg, buf); err != nil {
			return err
		}
	}
	return nil
}

func pricingSegments(ctx context.Context, db *sql.DB, expected int64) (map[archiveSegmentKey]*verifiedSegment, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var n int64
	if err := tx.QueryRowContext(ctx, "select count(*) from usage_archive_event_refs where raw_deleted_at_ms is not null").Scan(&n); err != nil {
		return nil, err
	}
	if n != expected {
		return nil, ErrArchiveIntegrity
	}
	if n == 0 {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `select s.run_id,s.sequence,s.file_name,s.compressed_bytes,s.content_sha256,s.event_count,s.event_hash_digest
 from usage_archive_segments s join usage_archive_runs a on a.id=s.run_id
 where a.deleted_event_count>0 and a.schema_version=? and a.format=? and s.status=? and s.verified_at_ms is not null`,
		usagearchive.SchemaVersion, usagearchive.FormatGzipJSONLV1, usagearchive.SegmentStatusVerified)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	segments := make(map[archiveSegmentKey]*verifiedSegment)
	for rows.Next() {
		var key archiveSegmentKey
		seg := &verifiedSegment{digest: sha256.New()}
		if err := rows.Scan(&key.run, &key.seq, &seg.name, &seg.bytes, &seg.checksum, &seg.count, &seg.events); err != nil {
			return nil, err
		}
		segments[key] = seg
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// A partially cleaned segment still has a digest over ALL of its events.
	refs, err := tx.QueryContext(ctx, `select r.run_id,r.segment_sequence,r.raw_event_id,r.event_hash,r.raw_deleted_at_ms is not null
 from usage_archive_event_refs r join usage_archive_runs a on a.id=r.run_id
 where a.deleted_event_count>0 order by r.run_id,r.raw_event_id`)
	if err != nil {
		return nil, err
	}
	defer refs.Close()
	var deleted int64
	for refs.Next() {
		var key archiveSegmentKey
		var id int64
		var eventHash string
		var removed bool
		if err := refs.Scan(&key.run, &key.seq, &id, &eventHash, &removed); err != nil {
			return nil, err
		}
		seg := segments[key]
		if seg == nil {
			return nil, ErrArchiveIntegrity
		}
		if removed {
			deleted++
			seg.used = true
		}
		seg.seen++
		usagearchive.AppendEventDigest(seg.digest, id, eventHash)
	}
	if err := refs.Err(); err != nil {
		return nil, err
	}
	if deleted != expected {
		return nil, ErrArchiveIntegrity
	}
	return segments, nil
}

func verifySegmentFile(ctx context.Context, root *os.Root, seg *verifiedSegment, buf []byte) error {
	name := filepath.FromSlash(seg.name)
	if !filepath.IsLocal(name) || filepath.Clean(name) != name || seg.bytes <= 0 {
		return ErrArchiveIntegrity
	}
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() != seg.bytes {
		return ErrArchiveIntegrity
	}
	file, err := root.Open(name)
	if err != nil {
		return ErrArchiveIntegrity
	}
	defer file.Close()
	digest := sha256.New()
	var size int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := file.Read(buf)
		size += int64(n)
		if size > seg.bytes {
			return ErrArchiveIntegrity
		}
		digest.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return ErrArchiveIntegrity
		}
	}
	if size != seg.bytes || hex.EncodeToString(digest.Sum(nil)) != seg.checksum {
		return ErrArchiveIntegrity
	}
	return nil
}
