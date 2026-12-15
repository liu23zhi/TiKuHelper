package extensionlogs

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	d04StatusFolder   = "d04-status-v11"
	d04StatusLifetime = 24 * time.Hour
	d04MaxStatusBytes = 512
)

var (
	d04StatusFile = regexp.MustCompile("^[1-9][0-9]{0,9}-[a-f0-9]{64}[.]json$")
	d04StageFile  = regexp.MustCompile("^[.]d04-stage-[a-f0-9]{32}$")
)

type d04Snapshot struct {
	ClientStatusReport
	ReceivedAt time.Time `json:"received_at"`
}

func validD04Snapshot(r ClientStatusReport) bool {
	return 0 <= r.QueuedBatches && r.QueuedBatches <= 64 && ValidClientStatusError(r.LastError) &&
		(r.QueuedBatches != 0 || r.LastError == "")
}

// Open an independent private folder. The configured logs root is a local
// trusted path, as for the receipt journal. It must exist before first write.
func (s *Store) openD04StatusFolder(create bool) (*os.Root, error) {
	if s.dir == "" {
		if create {
			return nil, ErrReceiptPath
		}
		return nil, os.ErrNotExist
	}
	dir := filepath.Join(s.dir, d04StatusFolder)
	fi, err := os.Lstat(dir)
	// No v1.1 files: avoid imposing any new check on an existing
	// legacy-only logs root just by scheduling an idle sweep.
	if !create && errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	base, baseErr := os.Lstat(s.dir)
	if baseErr != nil {
		return nil, baseErr
	}
	if !base.IsDir() || !diagnosticModeAllowed(s.dir, base, 0022) {
		return nil, ErrReceiptPath
	}
	if create && errors.Is(err, os.ErrNotExist) {
		if err = os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		fi, err = os.Lstat(dir)
	}
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() || !diagnosticModeAllowed(dir, fi, 0077) {
		return nil, ErrReceiptPath
	}
	return os.OpenRoot(dir)
}

// SaveD04StatusSnapshot owns storage only. A caller must independently verify
// the account, admitted device and current D04 consent before invoking it.
// One snapshot per owner/device pseudonym; no original device ID or history.
func (s *Store) SaveD04StatusSnapshot(owner int32, verifiedDeviceID string, report ClientStatusReport) (bool, error) {
	if owner <= 0 || !validDevice(verifiedDeviceID) || !validD04Snapshot(report) {
		return false, ErrClientStatusReport
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.policy()
	if err != nil || !p.Enabled {
		return false, err
	}
	s.d04Mu.Lock()
	defer s.d04Mu.Unlock()
	root, err := s.openD04StatusFolder(true)
	if err != nil {
		return false, err
	}
	defer root.Close()
	file := ownerFileName(owner, receiptKey("device", verifiedDeviceID)+".json")
	if fi, err := root.Lstat(file); err == nil {
		if !fi.Mode().IsRegular() || !diagnosticModeAllowed(filepath.Join(root.Name(), file), fi, 0077) {
			return false, ErrReceiptPath
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return false, err
	}
	tmp := ".d04-stage-" + hex.EncodeToString(nonce[:])
	out, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return false, err
	}
	defer root.Remove(tmp)
	snapshot := d04Snapshot{ClientStatusReport: report, ReceivedAt: s.now().UTC()}
	writeErr := json.NewEncoder(out).Encode(snapshot)
	if writeErr == nil {
		writeErr = out.Sync()
	}
	closeErr := out.Close()
	if err = errors.Join(writeErr, closeErr); err != nil {
		return false, err
	}
	if err = root.Rename(tmp, file); err != nil {
		return false, err
	}
	select {
	case s.wakeD04 <- struct{}{}:
	default:
	}
	return true, nil
}

func loadD04Snapshot(root *os.Root, name string) (out d04Snapshot, err error) {
	fi, err := root.Lstat(name)
	if err != nil {
		return out, err
	}
	if !fi.Mode().IsRegular() || !diagnosticModeAllowed(filepath.Join(root.Name(), name), fi, 0077) {
		return out, ErrReceiptPath
	}
	r, err := root.Open(name)
	if err != nil {
		return out, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, d04MaxStatusBytes+1))
	if err != nil {
		return out, err
	}
	var wire struct {
		QueuedBatches *int      `json:"queued_batches"`
		LastError     string    `json:"last_error"`
		ReceivedAt    time.Time `json:"received_at"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if len(data) > d04MaxStatusBytes || dec.Decode(&wire) != nil || wire.QueuedBatches == nil || wire.ReceivedAt.IsZero() ||
		!errors.Is(dec.Decode(new(any)), io.EOF) {
		return out, ErrClientStatusReport
	}
	out = d04Snapshot{
		ClientStatusReport: ClientStatusReport{QueuedBatches: *wire.QueuedBatches, LastError: wire.LastError},
		ReceivedAt:         wire.ReceivedAt,
	}
	if !validD04Snapshot(out.ClientStatusReport) {
		return out, ErrClientStatusReport
	}
	return out, nil
}

func liveD04Snapshot(snap d04Snapshot, now time.Time) bool {
	return !snap.ReceivedAt.After(now) && now.Before(snap.ReceivedAt.Add(d04StatusLifetime))
}

// D04StatusSnapshots returns only active snapshots for the specified owner,
// keyed by the same pseudonym as an actual diagnostic receipt.
func (s *Store) D04StatusSnapshots(owner int32) (map[string]ClientStatusReport, error) {
	out := map[string]ClientStatusReport{}
	if owner <= 0 {
		return out, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.policy()
	if err != nil || !p.Enabled {
		return out, err
	}
	s.d04Mu.Lock()
	defer s.d04Mu.Unlock()
	root, err := s.openD04StatusFolder(false)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return out, err
	}
	prefix := itoa32(owner) + "-"
	now := s.now().UTC()
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !d04StatusFile.MatchString(name) {
			continue
		}
		snap, err := loadD04Snapshot(root, name)
		if errors.Is(err, ErrClientStatusReport) || errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return out, err
		}
		if liveD04Snapshot(snap, now) {
			out[maskedDiagnosticID(strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".json"))] = snap.ClientStatusReport
		}
	}
	return out, nil
}

// Scan only v1.1 snapshot names in the private folder. Cleanup does not depend
// on the feature switch, a new upload or anyone viewing the page. Report an
// I/O failure rather than claiming deletion; it will be retried by the runner.
func (s *Store) sweepD04StatusSnapshots() (next time.Time, result error) {
	s.d04Mu.Lock()
	defer s.d04Mu.Unlock()
	root, err := s.openD04StatusFolder(false)
	if errors.Is(err, os.ErrNotExist) {
		return next, nil
	}
	if err != nil {
		return next, err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return next, err
	}
	now := s.now().UTC()
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case d04StatusFile.MatchString(name):
			snap, err := loadD04Snapshot(root, name)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil && !errors.Is(err, ErrClientStatusReport) {
				result = errors.Join(result, err)
				continue
			}
			if err == nil && liveD04Snapshot(snap, now) {
				at := snap.ReceivedAt.Add(d04StatusLifetime)
				if next.IsZero() || at.Before(next) {
					next = at
				}
				continue
			}
		case d04StageFile.MatchString(name):
			// No active writer can be present under the store lock. A private
			// leftover from an interrupted atomic save must not evade expiry.
			fi, err := entry.Info()
			if err != nil {
				result = errors.Join(result, err)
				continue
			}
			if !fi.Mode().IsRegular() || !diagnosticModeAllowed(filepath.Join(root.Name(), name), fi, 0077) {
				result = errors.Join(result, ErrReceiptPath)
				continue
			}
		default:
			continue
		}
		if err := root.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			result = errors.Join(result, fmt.Errorf("remove expired D04 snapshot: %w", err))
		}
	}
	return next, result
}

func (s *Store) runD04Cleanup(ctx context.Context, onError func(error)) {
	for ctx.Err() == nil {
		next, err := s.sweepD04StatusSnapshots()
		delay := time.Hour
		if err != nil {
			onError(err)
			delay = time.Minute
		}
		if !next.IsZero() {
			delay = min(delay, max(time.Millisecond, next.Sub(s.now())))
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
		case <-t.C:
		case <-s.wakeD04:
		}
		t.Stop()
	}
}
