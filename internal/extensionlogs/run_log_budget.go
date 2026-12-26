package extensionlogs

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"time"
)

// IsReceiptCapacityOnly distinguishes a protected, measured journal from
// a storage failure joined with a capacity report. Only the former can
// establish that no space is left for SQL bodies.
func IsReceiptCapacityOnly(err error) bool {
	switch err {
	case nil:
		return false
	case ErrReceiptCapacity:
		return true
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		for _, cause := range causes {
			if !IsReceiptCapacityOnly(cause) {
				return false
			}
		}
		return len(causes) != 0
	}
	return IsReceiptCapacityOnly(errors.Unwrap(err))
}

// The file length alone is not evidence that this is a readable receipt DB.
// Use a read-only connection and bounded schema/identity probes, never a sweep,
// integrity scan or migration in a GET or inside a consent transaction.
func (j *ReceiptJournal) readableRunLogBudgetSize() (int64, error) {
	path, err := j.path(false)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() == 0 {
		return 0, err
	}
	// Reject WAL before SQLite can create sidecars even on a read-only open.
	var versions [2]byte
	if _, err := file.ReadAt(versions[:], 18); err != nil || versions != [2]byte{1, 1} {
		return 0, ErrReceiptPath
	}
	db, err := openReceiptSQLite(path, url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(2000)"}})
	if err != nil {
		return 0, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err := checkRetentionJournal(ctx, tx); err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// Empty placeholders have no receipts. A marked database must also have its
// singleton identity and both core tables before its size can justify eviction.
func checkRetentionJournal(ctx context.Context, q receiptQuery) (bool, error) {
	ready, err := checkReadableReceiptDB(ctx, q)
	if err != nil || !ready {
		return false, err
	}
	var identity, segments, events int
	if err := q.QueryRowContext(ctx, `SELECT length(id), EXISTS(SELECT 1 FROM receipt_segments),
		EXISTS(SELECT 1 FROM receipt_events) FROM receipt_identity WHERE singleton=1`).Scan(&identity, &segments, &events); err != nil {
		return false, err
	}
	if identity != 16 {
		return false, &receiptStorageError{receiptFilename, "invalid receipt identity"}
	}
	return true, nil
}

// Immutable historical segments need validation only on first observation or
// replacement. The metadata walk still checks path permissions on every read.
func (s *Store) validateRunLogFiles(root *os.Root, files []legacyFile) error {
	if len(files) == 0 {
		s.runLogFiles = nil
		return nil
	}
	if s.runLogFiles == nil {
		s.runLogFiles = make(map[string]os.FileInfo, len(files))
	}
	// A background sweep populates this cache. Bound a cold read, retaining
	// any files already verified so the next attempt can make progress.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, file := range files {
		prev := s.runLogFiles[file.name]
		if prev != nil && os.SameFile(prev, file.info) && prev.Mode() == file.info.Mode() &&
			prev.Size() == file.info.Size() && prev.ModTime().Equal(file.info.ModTime()) {
			continue
		}
		if err := file.visit(ctx, root, func(Record, []byte) error { return nil }); err != nil {
			return err
		}
		s.runLogFiles[file.name] = file.info
	}
	if len(s.runLogFiles) != len(files) {
		s.runLogFiles = make(map[string]os.FileInfo, len(files))
		for _, file := range files {
			s.runLogFiles[file.name] = file.info
		}
	}
	return nil
}
