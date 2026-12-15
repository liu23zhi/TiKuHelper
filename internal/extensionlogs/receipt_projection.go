package extensionlogs

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// These files are derived views, not another ingestion source. Distinct
// prefixes keep the legacy reader and retention logic from counting them as
// canonical rows. Only this reserved namespace may be rewritten or reclaimed.
var (
	projectionKeyRE        = regexp.MustCompile(`^[0-9a-f]{64}$`)
	projectionFileRE       = regexp.MustCompile(`^(receipt|migrated)_u[1-9][0-9]{0,9}_m(extension|native_browser|native_exam)_dh[0-9a-f]{64}(_bh[0-9a-f]{64})?_s[0-9a-f-]{36}(_f[0-9a-f]{24})?_p[0-9]{8}\.jsonl$`)
	projectionTempRE       = regexp.MustCompile(`^\.receipt-view-[0-9a-f]{24}$`)
	errProjectionHeadroom  = errors.New("diagnostic file view needs cleanup before adding projected data")
	errProjectionUncounted = fmt.Errorf("cannot count a non-private diagnostic directory: %w", ErrReceiptPath)
)

const (
	projectionMaxBytes      = 64 << 20
	projectionMaxLegacyFile = 8 << 20
)

func projectionPrefix(k sessionKey, source string) (string, error) {
	if k.owner <= 0 || !KnownMode(k.mode) || !projectionKeyRE.MatchString(k.device) ||
		!launchRE.MatchString(k.launch) || k.launch != strings.ToLower(k.launch) ||
		(k.mode == ModeBrowser && !projectionKeyRE.MatchString(k.browser)) ||
		(k.mode != ModeBrowser && k.browser != "") ||
		(source != "" && !projectionKeyRE.MatchString(source)) {
		return "", ErrReceiptPath
	}
	dir, browser, kind, legacy := plainDir, "", "receipt", ""
	switch k.mode {
	case ModeBrowser:
		dir, browser = filepath.Join(browserDir, "h"+k.device), "_bh"+k.browser
	case ModeExam:
		dir = examDir
	}
	if source != "" {
		// The source fingerprint disambiguates old segments of one launch.
		// Keep this component within the portable 255-byte basename limit
		// without shortening either of the actual device/browser keys.
		kind, legacy = "migrated", "_f"+source[:24]
	}
	return filepath.Join(dir, fmt.Sprintf("%s_u%d_m%s_dh%s%s_s%s%s_p", kind, k.owner, k.mode, k.device, browser, k.launch, legacy)), nil
}

// Destination paths are application-generated. A pre-existing link or
// group-writable directory is not an authorized destination, even inside root.
func projectionDir(root *os.Root, dir string, create bool) error {
	var path string
	for _, part := range strings.Split(filepath.Clean(dir), string(filepath.Separator)) {
		path = filepath.Join(path, part)
		info, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) && create {
			if err = root.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			info, err = root.Lstat(path)
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return ErrReceiptPath
		}
		if !diagnosticModeAllowed(filepath.Join(root.Name(), path), info, 0022) {
			return errProjectionUncounted
		}
	}
	return nil
}

// The Store already serializes writers. Index the derived files by launch so
// a busy ingest path never rescans or rewrites other launch directories.
// Sweeps rebuild this index from disk, including at process start.
type projectionIndex struct {
	groups    map[string]map[string]int64
	bytes     int64
	uncounted bool // a real directory's resident bytes could not be checked
}

func (p *projectionIndex) group(name string, create bool) (string, map[string]int64) {
	cut := strings.LastIndex(name, "_p")
	if cut < 0 {
		return "", nil // a temporary recovery name is not a managed segment
	}
	prefix := name[:cut+2]
	files := p.groups[prefix]
	if files == nil && create {
		files = make(map[string]int64)
		p.groups[prefix] = files
	}
	return prefix, files
}
func (p *projectionIndex) put(name string, size int64) {
	_, files := p.group(name, true)
	p.bytes += size - files[name]
	files[name] = size
}

type projectionSet struct {
	root            *os.Root
	index           *projectionIndex
	kept            map[string]bool
	cap             int64
	blocked         map[string]bool
	pathErr         error
	headroomSkipped bool
}

// rememberDirIssue isolates known unusable directories found by inventory.
// Unexpected scan or write failures still stop reconciliation before pruning;
// otherwise missing live rows could be mistaken for expired projections.
func (p *projectionSet) rememberDirIssue(dir string, err error) bool {
	if !errors.Is(err, ErrReceiptPath) && !errors.Is(err, fs.ErrPermission) {
		return false
	}
	if p.blocked == nil {
		p.blocked = make(map[string]bool)
	}
	p.blocked[filepath.Clean(dir)] = true
	if errors.Is(err, errProjectionUncounted) || errors.Is(err, fs.ErrPermission) {
		p.index.uncounted = true
	}
	p.pathErr = errors.Join(p.pathErr, fmt.Errorf("diagnostic file view directory %q: %w", dir, err))
	return true
}

func (p *projectionSet) blockedProjection(prefix string) bool {
	if len(p.blocked) == 0 {
		return false
	}
	for dir := filepath.Dir(prefix); dir != "."; dir = filepath.Dir(dir) {
		if p.blocked[dir] {
			return true
		}
	}
	return false
}

func (p *projectionSet) remove(name string) error {
	// The inventory holds only regular reserved names. Recheck the path
	// and file before deleting so neither links nor other data are reclaimed.
	if err := projectionDir(p.root, filepath.Dir(name), false); err != nil {
		return err
	}
	info, err := p.root.Lstat(name)
	if err == nil && (!info.Mode().IsRegular() || !diagnosticModeAllowed(filepath.Join(p.root.Name(), name), info, 0)) {
		return ErrReceiptPath
	}
	if err == nil {
		err = p.root.Remove(name)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	prefix, files := p.index.group(name, false)
	p.index.bytes -= files[name]
	delete(files, name)
	if len(files) == 0 {
		delete(p.index.groups, prefix)
	}
	return nil
}

func (p *projectionSet) inventory() error {
	dirs := []string{plainDir, examDir}
	if err := projectionDir(p.root, browserDir, false); err == nil {
		hosts, err := fs.ReadDir(p.root.FS(), browserDir)
		if err != nil && !p.rememberDirIssue(browserDir, err) {
			return err
		}
		if err == nil {
			for _, h := range hosts {
				if hostHashRE.MatchString(h.Name()) {
					dirs = append(dirs, filepath.Join(browserDir, h.Name()))
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) && !p.rememberDirIssue(browserDir, err) {
		return err
	}
	for _, dir := range dirs {
		if err := projectionDir(p.root, dir, false); err != nil {
			if errors.Is(err, os.ErrNotExist) || p.rememberDirIssue(dir, err) {
				continue
			}
			return err
		}
		items, err := fs.ReadDir(p.root.FS(), filepath.ToSlash(dir))
		if err != nil {
			if p.rememberDirIssue(dir, err) {
				continue
			}
			return err
		}
		for _, item := range items {
			if !item.Type().IsRegular() {
				continue
			}
			name := filepath.Join(dir, item.Name())
			if projectionTempRE.MatchString(item.Name()) {
				if err := p.remove(name); err != nil {
					return err
				}
				continue
			}
			if !projectionFileRE.MatchString(item.Name()) {
				continue
			}
			info, err := item.Info()
			if err != nil {
				return err
			}
			if !diagnosticModeAllowed(filepath.Join(p.root.Name(), name), info, 0) {
				return ErrReceiptPath
			}
			p.index.put(name, info.Size())
		}
	}
	return nil
}

func (p *projectionSet) publish(name string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	_, files := p.index.group(name, false)
	old := files[name]
	dir := filepath.Dir(name)
	if err := projectionDir(p.root, dir, true); err != nil {
		return err
	}
	if info, err := p.root.Lstat(name); err == nil && (!info.Mode().IsRegular() || !diagnosticModeAllowed(filepath.Join(p.root.Name(), name), info, 0077)) {
		return ErrReceiptPath
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if old == int64(len(data)) && p.index.bytes <= p.cap {
		if existing, err := p.root.Open(name); err == nil {
			prior, err := io.ReadAll(io.LimitReader(existing, old+1))
			existing.Close()
			if err == nil && bytes.Equal(prior, data) {
				p.kept[name] = true
				return nil // exact replay and unchanged older segments do not rewrite the file
			}
		}
	}
	if p.index.bytes+int64(len(data)) > p.cap {
		// The old and temporary copy also count against disk headroom.
		if p.index.bytes-old+int64(len(data)) > p.cap {
			p.headroomSkipped = true
			return nil // optional view never evicts canonical events
		}
		if old != 0 {
			if err := p.remove(name); err != nil {
				return err
			}
			old = 0
		}
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".receipt-view-"+hex.EncodeToString(nonce[:]))
	out, err := p.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer p.root.Remove(tmp)
	_, err = out.Write(data)
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = p.root.Rename(tmp, name); err != nil {
		return err
	}
	p.kept[name] = true
	p.index.put(name, int64(len(data)))
	return nil
}

func (p *projectionSet) prune(prefix string) error {
	forGroup := func(names map[string]int64) error {
		for name := range names {
			if !p.kept[name] {
				if err := p.remove(name); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if prefix != "" {
		return forGroup(p.index.groups[prefix])
	}
	for _, names := range p.index.groups {
		if err := forGroup(names); err != nil {
			return err
		}
	}
	return nil
}

type projectionWriter struct {
	set    *projectionSet
	max    int64
	prefix string
	part   int
	buffer bytes.Buffer
}

func (w *projectionWriter) flush() error {
	if w.buffer.Len() == 0 {
		return nil
	}
	w.part++
	err := w.set.publish(fmt.Sprintf("%s%08d.jsonl", w.prefix, w.part), w.buffer.Bytes())
	w.buffer.Reset()
	return err
}
func (w *projectionWriter) put(prefix string, row DiagnosticReceiptRow) error {
	if w.set.blockedProjection(prefix) {
		return nil
	}
	line, err := json.Marshal(row)
	if err != nil {
		return err
	}
	if w.prefix != prefix || int64(w.buffer.Len()+len(line)+1) > w.max {
		if err := w.flush(); err != nil {
			return err
		}
	}
	if w.prefix != prefix {
		w.prefix, w.part = prefix, 0
	}
	w.buffer.Write(line)
	w.buffer.WriteByte('\n')
	return nil
}

func (j *ReceiptJournal) projectReceipts(ctx context.Context, w *projectionWriter, cut time.Time, only *sessionKey) error {
	path, err := j.path(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	db, err := openReceiptSQLite(path, url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(2000)"}})
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if ready, err := checkReceiptDB(ctx, tx); err != nil || !ready {
		return err
	}
	// Compute the previous high water mark in one sequence-window scan.
	// Filter before the window so expired rows cannot provide evidence.
	query := `WITH event_times AS (
		SELECT e.owner,e.mode,e.device,e.browser,e.launch,e.seq,e.event_ms,s.received_ms,e.level,e.event,e.duration_ms,e.count,e.version,e.event_seq,e.event_id,
			MAX(e.event_ms) OVER (PARTITION BY e.owner,e.mode,e.device,e.browser,e.launch ORDER BY e.event_seq
				ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS previous_peak
		FROM receipt_events e JOIN receipt_segments s ON s.id=e.segment_id WHERE s.received_ms>?`
	args := []any{cut.UnixMilli()}
	if only != nil {
		query += ` AND (e.owner,e.mode,e.device,e.browser,e.launch)=(?,?,?,?,?)`
		args = append(args, only.owner, only.mode, only.device, only.browser, only.launch)
	}
	rows, err := tx.QueryContext(ctx, query+`)
		SELECT owner,mode,device,browser,launch,seq,event_ms,received_ms,level,event,duration_ms,count,version,
			COALESCE(previous_peak>event_ms,0)
		FROM event_times
		ORDER BY owner,mode,device,browser,launch,event_ms,event_seq,event_id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var last sessionKey
	var prefix string
	for rows.Next() {
		var k sessionKey
		var row DiagnosticReceiptRow
		var event, received int64
		if err := rows.Scan(&k.owner, &k.mode, &k.device, &k.browser, &k.launch, &row.Seq, &event, &received,
			&row.Level, &row.Event, &row.DurationMS, &row.Count, &row.Version, &row.ClockRegressed); err != nil {
			return err
		}
		if k != last {
			prefix, err = projectionPrefix(k, "")
			if err != nil {
				return err
			}
			last = k
		}
		row.UserID, row.Mode, row.LaunchID = k.owner, k.mode, k.launch
		row.DeviceID, row.BrowserID = maskedDiagnosticID(k.device), maskedDiagnosticID(k.browser)
		row.Time, row.ReceivedAt = journalTime(event), journalTime(received)
		if err := w.put(prefix, row); err != nil {
			return err
		}
	}
	return rows.Err()
}

func projectLegacy(ctx context.Context, w *projectionWriter, root *os.Root, f legacyFile, cut time.Time) error {
	// Only the superseded flat directory needs migration. The legacy writer's
	// existing per-mode segments already occupy their intended directories.
	if filepath.Dir(f.name) != legacyDir || f.info.Size() > projectionMaxLegacyFile {
		return nil
	}
	var ordered []Record
	if err := f.visit(ctx, root, func(row Record, _ []byte) error {
		if row.ReceivedAt.After(cut) {
			ordered = append(ordered, row)
		}
		return nil
	}); err != nil || len(ordered) == 0 {
		return err
	}
	slices.SortFunc(ordered, func(a, b Record) int {
		if n := a.Time.Compare(b.Time); n != 0 {
			return n
		}
		// visit ensures existing source seqs are strictly increasing.
		if a.Seq < b.Seq {
			return -1
		}
		if a.Seq > b.Seq {
			return 1
		}
		return 0
	})
	k := receiptScope(ordered[0].UserID, ordered[0].Session)
	prefix, err := projectionPrefix(k, f.id)
	if err != nil {
		return err
	}
	for _, old := range ordered {
		row := DiagnosticReceiptRow{Session: old.Session, UserID: old.UserID, Seq: old.Seq,
			Level: old.Level, Event: old.Event, DurationMS: old.DurationMS, Count: old.Count,
			Time: old.Time.UTC().Format(time.RFC3339Nano), ReceivedAt: old.ReceivedAt.UTC().Format(time.RFC3339Nano)}
		row.DeviceID, row.BrowserID, row.LaunchID = maskedDiagnosticID(k.device), maskedDiagnosticID(k.browser), k.launch
		if err := w.put(prefix, row); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) syncReceiptProjection(ctx context.Context, p Policy, now time.Time, only *sessionKey) error {
	var root *os.Root
	var oldFiles []legacyFile
	var err error
	inventory := only == nil || s.projectionIndex == nil
	if inventory {
		root, oldFiles, _, err = s.collectLegacyFiles(false)
	} else {
		root, err = os.OpenRoot(s.dir)
	}
	if err != nil || root == nil {
		return err
	}
	defer root.Close()
	j := s.receiptJournal(p)
	journalBytes, err := j.physicalSize()
	if err != nil {
		return err
	}
	index := s.projectionIndex
	out := &projectionSet{root: root, index: index, kept: make(map[string]bool)}
	if inventory {
		out.index = &projectionIndex{groups: make(map[string]map[string]int64)}
		if err := out.inventory(); err != nil {
			return err
		}
		s.projectionIndex = out.index
		s.legacyBudgetBytes = legacyBytes(oldFiles)
	}
	out.cap = min(projectionMaxBytes, max(0, p.budget(s.unitBytes)-journalBytes-s.legacyBudgetBytes))
	if out.index.uncounted {
		// An uncounted real directory can still hold files. Limit safe views
		// to their known pre-pass bytes until a trustworthy inventory returns.
		// Keep this guard for scoped writes that reuse the same inventory.
		out.cap = min(out.cap, out.index.bytes)
	}
	if out.index.bytes > out.cap {
		if only != nil {
			return errProjectionHeadroom // reclaim asynchronously; primary write already committed
		}
		// Under pressure discard regenerable copies before reducing primary
		// retention. A future sweep retries all scopes with new headroom.
		if err := out.prune(""); err != nil {
			return err
		}
	}
	if out.cap == 0 {
		return out.pathErr
	}
	var activePrefix string
	if only != nil {
		activePrefix, err = projectionPrefix(*only, "")
		if err != nil {
			return err
		}
	}
	cut := p.cutoff(now)
	rebuild := func() error {
		w := &projectionWriter{set: out, max: s.segmentBytes}
		if err := j.projectReceipts(ctx, w, cut, only); err != nil {
			return err
		}
		if only == nil {
			for _, f := range oldFiles {
				if err := projectLegacy(ctx, w, root, f, cut); err != nil {
					return err
				}
			}
		}
		return w.flush()
	}
	if err := rebuild(); err != nil {
		return err
	}
	// Only the safe directories were indexed. Reconcile their complete
	// views before reporting unsafe siblings for maintenance retry.
	beforePrune := out.index.bytes
	err = out.prune(activePrefix)
	if err == nil && only == nil && !out.index.uncounted && out.headroomSkipped && out.index.bytes < beforePrune {
		// Expired views may have used the last bytes during the first pass.
		// Retry once with the same budget and deadline; don't prune again if
		// the second pass is partial, and never evict canonical data for a view.
		err = rebuild()
	}
	return errors.Join(err, out.pathErr)
}
