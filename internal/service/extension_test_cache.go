package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	MaxExtensionTestBytes = maxExtensionBytes
	testExtensionFile     = "current.bin"
)

var (
	ErrInvalidTestExtension  = errors.New("invalid test extension")
	ErrTestExtensionTooLarge = errors.New("test extension too large")
	ErrTestExtensionStorage  = errors.New("test extension storage unavailable")
)

type ExtensionTestRelease struct {
	ExtensionRelease
	Format         string `json:"format"`
	OriginalSHA256 string `json:"originalSha256"`
}

type ExtensionTestState struct {
	Enabled bool                  `json:"enabled"`
	Release *ExtensionTestRelease `json:"release"`
}

// Test releases never enter the store's source map, update scheduler or
// production metadata. One atomic replacement publishes both the toggle and
// the exact CRX so a crash during replacement cannot enable a new upload.
type extensionTestCache struct {
	mu    sync.RWMutex
	dir   string
	err   error
	state ExtensionTestState
	data  []byte
}

type extensionTestRecord struct {
	Enabled   bool      `json:"enabled"`
	Format    string    `json:"format"`
	SHA256    string    `json:"sha256"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (cache *extensionTestCache) safeDirectory(create bool) error {
	if create {
		if err := os.MkdirAll(cache.dir, 0700); err != nil {
			return err
		}
	}
	info, err := os.Lstat(cache.dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return ErrTestExtensionStorage
	}
	return nil
}

func (cache *extensionTestCache) load(root string) {
	cache.dir = filepath.Join(root, "ordinary-test")
	// Fail closed for this cache alone. An administrator can still delete or
	// replace a damaged file without losing a production extension.
	cache.err = ErrTestExtensionStorage
	if err := cache.safeDirectory(false); err != nil {
		if os.IsNotExist(err) {
			cache.err = nil
		}
		return
	}
	path := filepath.Join(cache.dir, testExtensionFile)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		cache.err = nil
		return
	}
	const maxRecord = MaxExtensionTestBytes + 1024
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxRecord {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxRecord+1))
	if err != nil || len(buf) > maxRecord {
		return
	}
	header, data, ok := bytes.Cut(buf, []byte{'\n'})
	var record extensionTestRecord
	if !ok || len(header) > 1024 || json.Unmarshal(header, &record) != nil || record.UpdatedAt.IsZero() ||
		record.SHA256 != extensionSHA256(data) {
		return
	}
	release, err := inspectTestExtension(data, record.Format, record.UpdatedAt)
	if err != nil {
		return
	}
	cache.state = ExtensionTestState{Enabled: record.Enabled, Release: &release}
	cache.data = data
	cache.err = nil
}

func (cache *extensionTestCache) snapshot() ExtensionTestState {
	state := cache.state
	if state.Release != nil {
		r := *state.Release
		state.Release = &r
	}
	return state
}

func (cache *extensionTestCache) save(state ExtensionTestState, data []byte) (ExtensionTestState, error) {
	r := state.Release
	header, err := json.Marshal(extensionTestRecord{Enabled: state.Enabled, Format: r.Format, SHA256: r.SHA256, UpdatedAt: r.UpdatedAt})
	if err != nil || cache.safeDirectory(true) != nil {
		return ExtensionTestState{}, ErrTestExtensionStorage
	}
	record := append(append(header, '\n'), data...)
	if err = writeExtensionAtomic(cache.dir, testExtensionFile, record); err != nil {
		return ExtensionTestState{}, ErrTestExtensionStorage
	}
	cache.state, cache.data, cache.err = state, data, nil
	return cache.snapshot(), nil
}

func (s *ExtensionStore) TestExtensionState() (ExtensionTestState, error) {
	cache := &s.testPackages
	cache.mu.RLock()
	defer cache.mu.RUnlock()
	return cache.snapshot(), cache.err
}

func (s *ExtensionStore) UploadTestExtension(data []byte, format string) (ExtensionTestState, error) {
	if len(data) > MaxExtensionTestBytes {
		return ExtensionTestState{}, ErrTestExtensionTooLarge
	}
	var err error
	switch format {
	case "zip":
		data, err = signTestExtension(data)
		if err != nil {
			return ExtensionTestState{}, err
		}
	case "crx":
		data = bytes.Clone(data)
	default:
		return ExtensionTestState{}, ErrInvalidTestExtension
	}
	release, err := inspectTestExtension(data, format, time.Now().UTC())
	if err != nil {
		return ExtensionTestState{}, err
	}
	cache := &s.testPackages
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return cache.save(ExtensionTestState{Release: &release}, data)
}

func (s *ExtensionStore) SetTestExtensionEnabled(enabled bool, digest string) (ExtensionTestState, error) {
	cache := &s.testPackages
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.err != nil {
		return ExtensionTestState{}, cache.err
	}
	if cache.state.Release == nil {
		return ExtensionTestState{}, ErrExtensionUnavailable
	}
	if cache.state.Release.SHA256 != digest {
		return ExtensionTestState{}, ErrExtensionChanged
	}
	if cache.state.Enabled == enabled {
		return cache.snapshot(), nil
	}
	state := cache.state
	state.Enabled = enabled
	return cache.save(state, cache.data)
}

func (s *ExtensionStore) DeleteTestExtension() (ExtensionTestState, error) {
	cache := &s.testPackages
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if err := cache.safeDirectory(false); err == nil {
		if err = os.Remove(filepath.Join(cache.dir, testExtensionFile)); err != nil && !os.IsNotExist(err) {
			return ExtensionTestState{}, ErrTestExtensionStorage
		}
	} else if !os.IsNotExist(err) {
		return ExtensionTestState{}, ErrTestExtensionStorage
	}
	cache.data, cache.state, cache.err = nil, ExtensionTestState{}, nil
	return cache.state, nil
}

func (s *ExtensionStore) DownloadTestExtension(digest string) (ExtensionTestRelease, []byte, error) {
	cache := &s.testPackages
	cache.mu.RLock()
	defer cache.mu.RUnlock()
	if !cache.state.Enabled || cache.state.Release == nil || cache.err != nil {
		return ExtensionTestRelease{}, nil, ErrExtensionUnavailable
	}
	if cache.state.Release.SHA256 != digest {
		return ExtensionTestRelease{}, nil, ErrExtensionChanged
	}
	return *cache.state.Release, bytes.Clone(cache.data), nil
}
