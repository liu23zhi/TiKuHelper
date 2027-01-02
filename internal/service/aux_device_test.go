package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func newAuxTestDB(t *testing.T) (db *struct{ DB any }) {
	_ = db
	return nil
}

func TestParseAuxFirmwareRealArtifactsAndTamperRejection(t *testing.T) {
	fwDir := filepath.Join("..", "..", "web", "public", "firmware", "ch552-webhid")
	zipBytes, err := os.ReadFile(filepath.Join(fwDir, "Ch552WebHid.zip"))
	if err != nil {
		t.Fatalf("read Ch552WebHid.zip: %v", err)
	}
	parsedZip, err := ParseAuxFirmwareUpload("Ch552WebHid.zip", zipBytes, "", nil)
	if err != nil {
		t.Fatalf("parse Ch552WebHid.zip failed: %v", err)
	}
	if parsedZip.Board != "CH552" || parsedZip.Protocol != Ch552ProtocolV3 || parsedZip.Boot0Version < 2 || parsedZip.Boot0ABI != 1 || parsedZip.AppVersion < 2 {
		t.Fatalf("unexpected parsed zip metadata: %+v", parsedZip)
	}
	if len(parsedZip.Boot0DigestHex) != 16 || len(parsedZip.OnlyADigestHex) != 16 ||
		!strings.Contains(parsedZip.ManifestJSON, parsedZip.Boot0DigestHex) ||
		!strings.Contains(parsedZip.ManifestJSON, parsedZip.OnlyADigestHex) {
		t.Fatalf("missing 64-bit identity digests in parsed zip manifest: b0=%q oa=%q", parsedZip.Boot0DigestHex, parsedZip.OnlyADigestHex)
	}
	if len(parsedZip.Boot0Data) != Ch552Boot0Size || len(parsedZip.OnlyAData) != Ch552OnlyASize || len(parsedZip.CopierData) != Ch552CopierSize || len(parsedZip.FullData) != Ch552FullFlashSize {
		t.Fatalf("unexpected segment sizes")
	}

	// Parse standalone 14 KiB .bin using fallback copier
	binBytes, err := os.ReadFile(filepath.Join(fwDir, "Ch552WebHid.bin"))
	if err != nil {
		t.Fatal(err)
	}
	parsedBin, err := ParseAuxFirmwareUpload("Ch552WebHid.bin", binBytes, "3.1.9", &parsedZip)
	if err != nil {
		t.Fatalf("parse Ch552WebHid.bin failed: %v", err)
	}
	if parsedBin.Version != "3.1.9" || parsedBin.FullSHA256 != parsedZip.FullSHA256 {
		t.Fatalf("unexpected parsed bin result: ver=%q sha=%s", parsedBin.Version, parsedBin.FullSHA256)
	}

	// Parse standalone .hex using fallback copier
	hexBytes, err := os.ReadFile(filepath.Join(fwDir, "Ch552WebHid.hex"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseAuxFirmwareUpload("Ch552WebHid.hex", hexBytes, "", &parsedZip); err != nil {
		t.Fatalf("parse Ch552WebHid.hex failed: %v", err)
	}

	// Parse standalone 5,632 B OnlyA.bin using fallback Boot0 + Copier
	onlyABytes, err := os.ReadFile(filepath.Join(fwDir, "OnlyA.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseAuxFirmwareUpload("OnlyA.bin", onlyABytes, "", &parsedZip); err != nil {
		t.Fatalf("parse OnlyA.bin failed: %v", err)
	}

	// Reject 1-bit flip inside OnlyA.bin
	tampered := append([]byte(nil), onlyABytes...)
	tampered[128] ^= 0x01
	if _, err := ParseAuxFirmwareUpload("OnlyA.bin", tampered, "", &parsedZip); err == nil {
		t.Fatal("expected tampered OnlyA.bin to be rejected")
	}
}

func TestAuxDevicePolicyWhitelistAndBlacklistEnforcement(t *testing.T) {
	db := newScriptTestDB(t)
	if err := db.AutoMigrate(&entity.AuxDevice{}, &entity.AuxFirmwareVersion{}, &entity.AuxDeviceUsageLog{}); err != nil {
		t.Fatal(err)
	}
	user := entity.User{ID: 7, Username: "alice"}

	// Default mode is blacklist_only: unknown normal SN is allowed and auto-registered.
	res, err := AuthorizeAuxDeviceWithDB(db, user, AuxDeviceAuthorizeInput{SN: "1234abcd", Boot0Version: 1, AppVersion: 1})
	if err != nil || !res.Allowed || res.SN != "1234ABCD" || res.AuthMode != entity.AuxDeviceAuthModeBlacklistOnly {
		t.Fatalf("unexpected default auth result: %+v err=%v", res, err)
	}

	// Blacklist device -> rejected in blacklist_only.
	dev, err := UpsertAuxDeviceWithDB(db, user, AuxDeviceUpsertInput{SN: "1234ABCD", Status: entity.AuxDeviceStatusBlacklist, Label: "TestKey"})
	if err != nil || dev.Status != entity.AuxDeviceStatusBlacklist {
		t.Fatalf("upsert blacklist failed: %+v err=%v", dev, err)
	}
	res, err = AuthorizeAuxDeviceWithDB(db, user, AuxDeviceAuthorizeInput{SN: "1234ABCD"})
	if err != nil || res.Allowed {
		t.Fatalf("blacklisted device must be denied: %+v err=%v", res, err)
	}

	// Switch to whitelist_only -> normal device denied, whitelisted device allowed.
	if _, err := UpdateAuxDevicePolicyWithDB(db, entity.AuxDeviceAuthModeWhitelistOnly); err != nil {
		t.Fatal(err)
	}
	res, err = AuthorizeAuxDeviceWithDB(db, user, AuxDeviceAuthorizeInput{SN: "CAFEBABE"})
	if err != nil || res.Allowed {
		t.Fatalf("non-whitelisted device must be denied in whitelist_only: %+v err=%v", res, err)
	}
	if _, err := UpsertAuxDeviceWithDB(db, user, AuxDeviceUpsertInput{SN: "CAFEBABE", Status: entity.AuxDeviceStatusWhitelist}); err != nil {
		t.Fatal(err)
	}
	res, err = AuthorizeAuxDeviceWithDB(db, user, AuxDeviceAuthorizeInput{SN: "CAFEBABE"})
	if err != nil || !res.Allowed {
		t.Fatalf("whitelisted device must be allowed: %+v err=%v", res, err)
	}

	// Usage log association & idempotent update with ClientRunLogID
	if err := RecordAuxDeviceUsageWithDB(db, "CAFEBABE", 7, 11, 99, nil, "", "script_activate", time.Now()); err != nil {
		t.Fatal(err)
	}
	logID := int64(501)
	if err := RecordAuxDeviceUsageWithDB(db, "CAFEBABE", 7, 11, 99, &logID, "launch-uuid-1", "script_run_log", time.Now()); err != nil {
		t.Fatal(err)
	}
	usage, err := ListAuxDeviceUsageLogsWithDB(db, AuxDeviceUsageLogFilter{SN: "CAFEBABE"})
	if err != nil || usage.Total != 1 || len(usage.Items) != 1 || usage.Items[0].ClientRunLogID == nil || *usage.Items[0].ClientRunLogID != 501 {
		t.Fatalf("unexpected usage log list: %+v err=%v", usage, err)
	}
}

func TestBootstrapV2CommandSetWindowMinimizeAndAuxCapture(t *testing.T) {
	cat := DefaultBootstrapReleaseCatalog()
	cat.X64.SHA256 = strings.Repeat("a", 64)
	cat.X86.SHA256 = strings.Repeat("b", 64)
	cmds := BuildScriptCommandSet("https://script.example.com/abc-locator", cat)
	if cmds.DefaultFormat != ScriptCommandFormatBootstrapHTTP {
		t.Fatalf("default format should be bootstrapHttp, got %q", cmds.DefaultFormat)
	}
	for name, cmd := range map[string]string{
		"bootstrapHttp":  cmds.BootstrapHTTP,
		"bootstrapHttps": cmds.BootstrapHTTPS,
		"bootstrapCurl":  cmds.BootstrapCurl,
	} {
		if cmd == "" {
			t.Fatalf("%s command empty", name)
		}
		if !strings.Contains(cmd, "VID_1209&PID_C55D") || !strings.Contains(cmd, "TIKU_AUX_DEVICE_SN") {
			t.Fatalf("%s missing line-1 CH552 capture: %s", name, cmd)
		}
		if !strings.Contains(cmd, "ShowWindow($h,6)") {
			t.Fatalf("%s missing SW_MINIMIZE(6): %s", name, cmd)
		}
		for _, forbidden := range []string{"-WindowStyle Hidden", "WindowStyle Hidden", "mshta", "-EncodedCommand", "iex("} {
			if strings.Contains(strings.ToLower(cmd), strings.ToLower(forbidden)) {
				t.Fatalf("%s contains forbidden token %q: %s", name, forbidden, cmd)
			}
		}
		if !strings.Contains(cmd, "--entry 'https://script.example.com/abc-locator'") {
			t.Fatalf("%s missing --entry argument: %s", name, cmd)
		}
	}
	if !strings.Contains(cmds.BootstrapHTTP, "http://script.example.com/downloads/tiku-bootstrap/windows/x64/") {
		t.Fatalf("bootstrapHttp should use HTTP download for Win7 RTM compatibility: %s", cmds.BootstrapHTTP)
	}
	if !strings.Contains(cmds.BootstrapHTTPS, "https://script.example.com/downloads/tiku-bootstrap/windows/x64/") {
		t.Fatalf("bootstrapHttps should use HTTPS download: %s", cmds.BootstrapHTTPS)
	}
	if !strings.Contains(cmds.BootstrapCurl, "curl.exe -fsSL --proto =https --tlsv1.2") {
		t.Fatalf("bootstrapCurl missing curl.exe TLS1.2 invocation: %s", cmds.BootstrapCurl)
	}
}
