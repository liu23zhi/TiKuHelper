package model

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"strings"
	"testing"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestPrepareImagesRejectsInvalidDataAndUntrustedDigests(t *testing.T) {
	pngBytes := testPNG(t)
	b64 := base64.StdEncoding.EncodeToString
	forged := bytes.Clone(pngBytes)
	binary.BigEndian.PutUint32(forged[16:20], 10_000_000)
	binary.BigEndian.PutUint32(forged[29:33], crc32.ChecksumIEEE(forged[12:29]))
	const url = "https://images.example/abc.png?signature=abc)"
	invalid := []QuestionImageEvidence{
		{Base64: "invalid"},
		{Base64: b64([]byte("<svg></svg>"))},
		{Base64: b64([]byte("<html>blocked</html>")), MimeType: "image/png"},
		{Base64: b64(pngBytes[:33])},
		{Base64: b64(forged)},
		{Base64: b64(pngBytes), MimeType: "image/jpeg"},
		{Base64: strings.Repeat("A", base64.StdEncoding.EncodedLen(MaxQuestionImageBytes)+4)},
	}
	for i := range invalid {
		invalid[i].URL = url
		invalid[i].SHA256 = "untrusted"
	}
	option := 2
	valid := QuestionImageEvidence{URL: url, Base64: b64(pngBytes), SHA256: "untrusted", OptionIndex: &option}
	evidence := &QuestionEvidence{Version: 2, StemImages: invalid, OptionImages: []QuestionImageEvidence{valid}, QuestionScreenshot: &valid}
	evidence.PrepareImages()
	for i, v := range evidence.StemImages {
		if v.URL != url || v.Base64 != "" || v.SHA256 != "" || v.MimeType != "" {
			t.Errorf("malformed image %d did not fall back to URL", i)
		}
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(pngBytes))
	if evidence.QuestionScreenshot == nil || evidence.QuestionScreenshot.URL != "" || evidence.QuestionScreenshot.SHA256 != digest || evidence.OptionImages[0].SHA256 != digest || evidence.OptionImages[0].MimeType != "image/png" {
		t.Fatal("valid inline bytes or verified identities lost")
	}
	metadata := evidence.WithoutImageData()
	encoded, err := json.Marshal(metadata)
	if err != nil || strings.Contains(string(encoded), b64(pngBytes)) || strings.Contains(string(encoded), "base64") || !strings.Contains(string(encoded), digest) {
		t.Fatalf("bad metadata %s %v", encoded, err)
	}
	*metadata.OptionImages[0].OptionIndex = 3
	if *evidence.OptionImages[0].OptionIndex != 2 || evidence.QuestionScreenshot.Base64 != b64(pngBytes) || evidence.OptionImages[0].Base64 != b64(pngBytes) {
		t.Fatal("metadata copy modified the model input")
	}
}

func TestPrepareImagesBoundedAcrossGroups(t *testing.T) {
	body := testPNG(t)
	budget := len(body)
	item := QuestionImageEvidence{Base64: base64.StdEncoding.EncodeToString(body)}
	next := item
	pixels := 16_000_000
	item.prepare(&budget, &pixels)
	next.prepare(&budget, &pixels)
	if budget != 0 || item.Base64 == "" || next.Base64 != "" {
		t.Fatal("per-question budget ignored")
	}
	if MaxQuestionImagesBytes != 16<<20 || MaxQuestionImageBytes != 8<<20 {
		t.Fatal("protocol size limits changed")
	}
	e := &QuestionEvidence{QuestionScreenshot: &QuestionImageEvidence{Base64: "bad", URL: "https://invalid.test/screenshot"}}
	e.PrepareImages()
	if e.QuestionScreenshot != nil {
		t.Fatal("screenshots cannot use URLs")
	}
	for _, raw := range []string{"blob:https://example/a", "data:image/png;base64,AA", "https://name:p@example.com/img", "file:///tmp/foo", "javascript:alert(1)"} {
		if QuestionImageURL(raw) != "" {
			t.Errorf("unsafe address accepted %q", raw)
		}
	}
}

func TestBrowserImagesDoNotBypassAdmissionOrRetainCacheBytes(t *testing.T) {
	item := QuestionImageEvidence{Base64: base64.StdEncoding.EncodeToString(testPNG(t))}
	evidence := &QuestionEvidence{StemImages: []QuestionImageEvidence{item}}
	if !evidence.UsesInlineImages() || (*QuestionEvidence)(nil).UsesInlineImages() || (&QuestionEvidence{StemImages: []QuestionImageEvidence{{URL: "https://example.com"}}}).UsesInlineImages() {
		t.Fatal("versionless upload/legacy admission changed")
	}
	evidence.PrepareImages()
	first := evidence.StemImages[0].prepared
	evidence.PrepareImages()
	data, _ := evidence.StemImages[0].ImageBytes(MaxQuestionImageBytes)
	if first == nil || evidence.StemImages[0].prepared != first || len(data) == 0 || &data[0] != &first.body[0] {
		t.Fatal("base64 was decoded more than once")
	}
	copy := evidence.WithoutImageData()
	if copy.StemImages[0].prepared != nil || copy.StemImages[0].Base64 != "" {
		t.Fatal("cache copy retained decoded or encoded pixels")
	}
}
