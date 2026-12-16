package service

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/testfixture"
)

func TestExtensionTestCacheSeparateRestartAndTampering(t *testing.T) {
	dir := t.TempDir()
	main := newExtensionFixture(t)
	mainCRX := main.build(t, "6.3.0", testfixture.ExtensionFiles(false))
	if m, err := validateExtensionCRX(mainCRX, main.id); err != nil || !m.OrdinaryNative {
		t.Fatalf("signed capability: %+v %v", m, err)
	}
	if _, err := validateExtensionCRX(mainCRX, DefaultEdgeExtensionID); err == nil {
		t.Fatal("accepted a wrong production identity")
	}
	open := func() *ExtensionStore {
		t.Helper()
		s, err := NewExtensionStore(ExtensionStoreConfig{Directory: dir, Interval: time.Hour, IDs: map[string]string{"edge": main.id}})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	store := open()
	production := cachedExtension{data: mainCRX, release: ExtensionRelease{
		Source: "edge", ExtensionID: main.id, Version: "6.3.0", Size: int64(len(mainCRX)), SHA256: extensionSHA256(mainCRX), OrdinaryNative: true}}
	if err := store.persist("edge", production); err != nil {
		t.Fatal(err)
	}
	store = open()
	assertStore := func() {
		t.Helper()
		r, data, err := store.Download("edge", production.release.SHA256)
		if err != nil || !bytes.Equal(data, mainCRX) || r.OrdinaryNative {
			t.Fatalf("production package or original ID requirement changed: %+v %v", r, err)
		}
		if _, _, err = store.Download("test", ""); !errors.Is(err, ErrExtensionSourceNotConfigured) {
			t.Fatal("test source entered production")
		}
	}
	assertStore()
	archive, err := testfixture.ExtensionZIP(testfixture.ExtensionFiles(false))
	if err != nil {
		t.Fatal(err)
	}
	upload, err := store.UploadTestExtension(archive, "zip")
	if err != nil || upload.Enabled || upload.Release == nil || upload.Release.Source != "test" ||
		upload.Release.OriginalSHA256 != extensionSHA256(archive) || upload.Release.SHA256 == upload.Release.OriginalSHA256 ||
		upload.Release.ExtensionID == DefaultEdgeExtensionID || !upload.Release.OrdinaryNative {
		t.Fatalf("test upload %+v %v", upload, err)
	}
	digest := upload.Release.SHA256
	if _, _, err = store.DownloadTestExtension(digest); !errors.Is(err, ErrExtensionUnavailable) {
		t.Fatal("uploaded package went live without approval")
	}
	if _, err = store.SetTestExtensionEnabled(true, digest); err != nil {
		t.Fatal(err)
	}
	store = open()
	meta, crx, err := store.DownloadTestExtension(digest)
	if err != nil || meta != *upload.Release || extensionSHA256(crx) != digest {
		t.Fatalf("enabled restart: %+v %v", meta, err)
	}
	if m, err := validateExtensionCRX(crx, meta.ExtensionID); err != nil || m.Name != "本机构建" {
		t.Fatalf("signed result: %+v %v", m, err)
	}
	valid := bytes.Clone(crx)
	crx[len(crx)-1] ^= 1
	if _, err = store.UploadTestExtension(crx, "crx"); !errors.Is(err, ErrInvalidTestExtension) {
		t.Fatalf("accepted altered CRX: %v", err)
	}
	if _, data, err := store.DownloadTestExtension(digest); err != nil || !bytes.Equal(data, valid) {
		t.Fatal("failed upload or caller mutated a live package")
	}
	legacy := main.build(t, "6.3.0", testfixture.ExtensionFiles(true))
	next, err := store.UploadTestExtension(legacy, "crx")
	if err != nil || next.Enabled || next.Release.Format != "crx" || next.Release.SHA256 != extensionSHA256(legacy) ||
		next.Release.OriginalSHA256 != next.Release.SHA256 || next.Release.ExtensionID != main.id {
		t.Fatalf("legacy CRX replacement: %+v %v", next, err)
	}
	if _, err = store.SetTestExtensionEnabled(true, digest); !errors.Is(err, ErrExtensionChanged) {
		t.Fatal("stale approval enabled a replacement")
	}
	if _, err = store.SetTestExtensionEnabled(true, next.Release.SHA256); err != nil {
		t.Fatal(err)
	}
	if _, _, err = store.DownloadTestExtension(digest); !errors.Is(err, ErrExtensionChanged) {
		t.Fatal("stale package request succeeded")
	}
	store = open()
	assertStore()
	file := filepath.Join(dir, "ordinary-test", testExtensionFile)
	persisted, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// Alter both the stored digest and the body. Checking the hash alone
	// would let the unverified bytes through after a restart.
	persisted[len(persisted)-1] ^= 1
	badHash := extensionSHA256(persisted[len(persisted)-len(legacy):])
	persisted = bytes.Replace(persisted, []byte(next.Release.SHA256), []byte(badHash), 1)
	if err = os.WriteFile(file, persisted, 0600); err != nil {
		t.Fatal(err)
	}
	store = open()
	if _, _, err = store.DownloadTestExtension(badHash); !errors.Is(err, ErrExtensionUnavailable) {
		t.Fatal("tampering survived startup validation")
	}
	if _, err = store.TestExtensionState(); !errors.Is(err, ErrTestExtensionStorage) {
		t.Fatal("damaged state hidden from admin")
	}
	if _, err = store.DeleteTestExtension(); err != nil {
		t.Fatal(err)
	}
	store = open()
	if state, err := store.TestExtensionState(); err != nil || state.Enabled || state.Release != nil {
		t.Fatalf("delete did not persist: %+v %v", state, err)
	}
	assertStore()
}

func TestReviewRebateStoresIgnoreExtensionTestPackage(t *testing.T) {
	clearExtensionSettingsEnvironment(t)
	t.Setenv("EXTENSION_CACHE_DIR", t.TempDir())
	db := newReviewRebateTestDB(t)
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	store, err := newConfiguredExtensionStore(db)
	if err != nil {
		t.Fatal(err)
	}
	user := seedReviewRebateUser(t, db, 1, "rebate-stores", "user")
	edge := seedReviewRebateProgram(t, db, true, 1, 5, 0.6)
	chrome, err := CreateReviewRebateProgramWithDB(db, entity.ReviewRebateProgram{
		Name: "Chrome", Source: "chrome", Enabled: true, MaxClaimsPerUser: 1, MaxAmountPerUser: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	edgeID, chromeID := strings.Repeat("e", 32), strings.Repeat("c", 32)
	settings := ExtensionUpdateSettings{AutoUpdate: true, IntervalMinutes: 60, EdgeID: edgeID, ChromeID: chromeID}
	chromeURL := "https://chromewebstore.google.com/detail/" + chromeID
	var pendingChrome int32
	check := func() {
		t.Helper()
		config := store.Configuration()
		if config.Config != settings || len(config.Sources) != 2 || config.Sources[0].Available || config.Sources[1].Available {
			t.Fatalf("expected unchanged settings and no official cache: %+v", config)
		}
		if enabled, err := ReviewRebateAvailabilityWithDB(db); err != nil || enabled != (settings.EdgeID != "" || settings.ChromeID != "") {
			t.Fatalf("rebate availability = %v, %v for %+v", enabled, err, settings)
		}
		for _, want := range []struct {
			source, id, url string
			pending         int32
		}{
			{"edge", settings.EdgeID, "https://microsoftedge.microsoft.com/addons/detail/" + edgeID, 0},
			{"chrome", settings.ChromeID, chromeURL, pendingChrome},
		} {
			view, err := GetReviewRebateStoreProgramViewWithDB(db, user.ID, want.source)
			if want.id == "" {
				if !errors.Is(err, ErrReviewRebateDisabled) {
					t.Fatalf("unconfigured %s: %v", want.source, err)
				}
			} else if err != nil || view.Program.StoreURL != want.url || view.CanClaim != (want.pending == 0) || view.PendingClaimID != want.pending {
				t.Fatalf("%s rebate entry: %+v %v", want.source, view, err)
			}
		}
	}
	save := func() {
		t.Helper()
		if _, err := store.UpdateSettingsWithDB(db, settings); err != nil {
			t.Fatal(err)
		}
		check()
	}
	save()
	settings.AutoUpdate = false
	save()

	archive, err := testfixture.ExtensionZIP(testfixture.ExtensionFiles(false))
	if err != nil {
		t.Fatal(err)
	}
	upload := func(data []byte, format string) string {
		t.Helper()
		state, err := store.UploadTestExtension(data, format)
		if err != nil || state.Enabled || state.Release == nil || state.Release.Format != format {
			t.Fatalf("test upload: %+v %v", state, err)
		}
		check()
		return state.Release.SHA256
	}
	toggle := func(enabled bool, digest string) {
		t.Helper()
		if state, err := store.SetTestExtensionEnabled(enabled, digest); err != nil || state.Enabled != enabled {
			t.Fatalf("test toggle: %+v %v", state, err)
		}
		check()
	}
	digest := upload(archive, "zip")
	toggle(true, digest)
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		UserID: user.ID, ProgramID: chrome.ID, Source: "chrome", ScreenshotSHA256: reviewRebateFixtureDigest("c1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	pendingChrome = claim.ID
	toggle(false, digest)
	toggle(true, digest)
	replacement := upload(newExtensionFixture(t).build(t, "6.3.0", testfixture.ExtensionFiles(false)), "crx")
	toggle(true, replacement)

	// A live test package cannot substitute for either missing store ID.
	settings.EdgeID = ""
	save()
	if _, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		UserID: user.ID, ProgramID: edge.ID, Source: "edge", ScreenshotSHA256: reviewRebateFixtureDigest("e1"),
	}); !errors.Is(err, ErrReviewRebateDisabled) {
		t.Fatalf("submission without an Edge ID: %v", err)
	}
	settings.ChromeID = ""
	save()
	if _, _, err := store.DownloadTestExtension(replacement); err != nil {
		t.Fatalf("clearing store IDs disabled the test package: %v", err)
	}
	settings.EdgeID, settings.ChromeID = edgeID, chromeID
	save()
	if state, err := store.DeleteTestExtension(); err != nil || state.Enabled || state.Release != nil {
		t.Fatalf("test delete: %+v %v", state, err)
	}
	check()
	stored, err := GetReviewRebateClaimWithDB(db, claim.ID)
	if err != nil || stored.StoreURLSnapshot != chromeURL || stored.ExtensionIDSnapshot != chromeID {
		t.Fatalf("lost original Chrome target: %+v %v", stored, err)
	}
	// The claim still goes through normal review and receives the configured
	// gift, even if a different test package is enabled before approval.
	toggle(true, upload(archive, "zip"))
	admin := seedReviewRebateUser(t, db, 2, "rebate-admin", "admin")
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{ProgramID: chrome.ID, Amount: 1, Enabled: true})
	if _, err := ScoreReviewRebateClaimWithDB(db, claim.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := DecideReviewRebateClaimWithDB(db, admin, claim.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	var wallet entity.User
	if err := db.First(&wallet, user.ID).Error; err != nil || wallet.GiftBalance != 1 || wallet.Balance != 0 {
		t.Fatalf("expected one gift credit and unchanged principal, got %v/%v: %v", wallet.GiftBalance, wallet.Balance, err)
	}
}

func TestExtensionTestArchiveGuard(t *testing.T) {
	archive := func(files map[string]string) []byte {
		t.Helper()
		data, err := testfixture.ExtensionZIP(files)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	invalid := func(label string, data []byte) {
		t.Helper()
		if _, _, ok := validateTestArchive(data, nil); ok {
			t.Fatalf("accepted %s", label)
		}
	}
	for _, legacy := range []bool{true, false} {
		if _, _, ok := validateTestArchive(archive(testfixture.ExtensionFiles(legacy)), nil); !ok {
			t.Fatal("valid build rejected")
		}
	}
	for _, name := range []string{"../hidden", "dir//x", "/outside", "C:/file", "folder\\file", "CON.txt", "file. ", "a:b", "Manifest.json", "manifest.json/nested"} {
		files := testfixture.ExtensionFiles(false)
		files[name] = "bad"
		invalid(name, archive(files))
	}
	for _, pair := range [][2]string{{"nativeMessaging", "history"}, {"storage", "tabs"}, {"*://*.chaoxing.com/*", "<all_urls>"}, {"extension-worker.js", "other.js"}, {`"version":"6.3.0"`, `"version":"1","version":"6.3.0"`}, {`"manifest_version":3`, `"manifest_version":2`}} {
		files := testfixture.ExtensionFiles(false)
		files["manifest.json"] = strings.Replace(files["manifest.json"], pair[0], pair[1], 1)
		invalid(pair[0], archive(files))
	}
	for _, name := range []string{"manifest.json", "extension-worker.js", "ordinary-native-authority.js", "ordinary-question-cache.js", "extension-agreement-config.js"} {
		files := testfixture.ExtensionFiles(false)
		delete(files, name)
		invalid(name, archive(files))
	}
	files := testfixture.ExtensionFiles(false)
	files["data"] = strings.Repeat("X", 2<<20)
	invalid("inflation bomb", archive(files))
	data := archive(testfixture.ExtensionFiles(false))
	data[30] ^= 1
	invalid("local directory mismatch", data)
	var link bytes.Buffer
	writer := zip.NewWriter(&link)
	for k, v := range testfixture.ExtensionFiles(false) {
		f, _ := writer.Create(k)
		_, _ = f.Write([]byte(v))
	}
	h := &zip.FileHeader{Name: "link"}
	h.SetMode(os.ModeSymlink | 0777)
	if _, err := writer.CreateHeader(h); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	invalid("symlink", link.Bytes())
}
