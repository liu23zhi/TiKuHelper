package service

import (
	"bytes"
	"errors"
	"image"
	"image/gif"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

// Use the actual upload service and UAPI multipart encoder. The only supplier
// is a loopback server; it reads the product's pre-existing relay store in
// process instead of opening a public listener or fetching a remote URL.
func TestD08TicketUploadUsesSameNormalizedImageAcrossChannels(t *testing.T) {
	db := newTicketAttachmentTestDB(t)
	if err := saveSystemSettingValue(db, UAPIAPIKeySettingKey, imageFixtureKey, "isolated D08 fixture"); err != nil {
		t.Fatal(err)
	}
	enabled := true
	if err := SetTicketImageModerationEnabledWithDB(db, &enabled); err != nil {
		t.Fatal(err)
	}
	user := &entity.User{ID: 1, Username: "d08-fixture", Role: "user", Status: "enabled"}
	if err := db.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	ticket := seedTicketAttachmentTicket(t, db, user.ID)

	type suppliedImage struct {
		field, token, mediaType string
		data                    []byte
	}
	var calls atomic.Int32
	var omitVerdict atomic.Bool
	supplied := make(chan suppliedImage, 12)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/supplier" || r.Header.Get("Authorization") != "Bearer "+imageFixtureKey {
			t.Error("provider must receive an authenticated POST only at the loopback supplier")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := r.ParseMultipartForm(MaxTicketAttachmentBytes); err != nil {
			t.Error("invalid supplier multipart request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
		var seen suppliedImage
		files, addresses := r.MultipartForm.File["file"], r.MultipartForm.Value["url"]
		switch {
		case len(files) == 1 && len(addresses) == 0:
			file, err := files[0].Open()
			if err != nil {
				t.Error("cannot read supplier multipart file")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer file.Close()
			seen.field = "file"
			seen.data, err = io.ReadAll(io.LimitReader(file, MaxTicketAttachmentBytes+1))
			if err != nil {
				t.Error("cannot read supplier file bytes")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		case len(files) == 0 && len(addresses) == 1:
			const relayPrefix = "/api/public/sensitive-image-relay/"
			loc, err := url.Parse(addresses[0])
			if err != nil || loc.Scheme != "http" || loc.Host != r.Host || !strings.HasPrefix(loc.Path, relayPrefix) {
				t.Error("the server must generate a URL under the configured fixture relay")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			seen.field, seen.token = "url", strings.TrimPrefix(loc.Path, relayPrefix)
			seen.data, seen.mediaType, err = TakeSensitiveImageRelay(seen.token)
			if err != nil {
				t.Error("supplier cannot read temporary image during the review request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		default:
			t.Error("supplier must get exactly one file or URL, never both")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		supplied <- seen
		w.Header().Set("Content-Type", "application/json")
		if omitVerdict.Load() {
			_, _ = io.WriteString(w, `{"label":"fixture has no usable verdict"}`)
			return
		}
		_, _ = io.WriteString(w, `{"is_nsfw":false}`)
	}))
	t.Cleanup(upstream.Close)
	withTicketAttachmentNSFWURL(t, upstream.URL+"/supplier")

	// Start from a valid but uncompressed PNG to show the encoder is effective,
	// not merely that the upload path strips an appended marker.
	const marker = "D08-SYNTHETIC-TRAILER"
	var smallPNG bytes.Buffer
	uncompressed := png.Encoder{CompressionLevel: png.NoCompression}
	if err := uncompressed.Encode(&smallPNG, image.NewRGBA(image.Rect(0, 0, 48, 48))); err != nil {
		t.Fatal(err)
	}
	small := append(bytes.Clone(smallPNG.Bytes()), marker...)
	large := d08LargePNG(t)
	animation := append(ticketAttachmentTestGIF(t, 24, 24, 3), marker...)
	_, normalizedSmall, err := safeTicketAttachmentImage(small)
	if err != nil || len(normalizedSmall) >= smallPNG.Len() {
		t.Fatalf("fixture did not compress a valid PNG: %d -> %d bytes, error=%v", smallPNG.Len(), len(normalizedSmall), err)
	}
	_, normalizedLarge, err := safeTicketAttachmentImage(large)
	if err != nil || len(normalizedLarge) <= SensitiveImageDirectMaxBytes {
		t.Fatalf("fixture must be a valid PNG whose normalized bytes exceed the direct limit: bytes=%d error=%v", len(normalizedLarge), err)
	}
	t.Logf("PNG fixture bytes: small %d -> %d, large %d -> %d (direct limit %d)", len(small), len(normalizedSmall), len(large), len(normalizedLarge), SensitiveImageDirectMaxBytes)

	check := func(raw []byte, wantField string, wantReject bool) []byte {
		t.Helper()
		before := calls.Load()
		var beforeRows, afterRows int64
		if err := db.Model(&entity.TicketAttachment{}).Count(&beforeRows).Error; err != nil {
			t.Fatal(err)
		}
		info, err := StoreTicketAttachmentWithDB(db, user, ticket.ID, raw)
		if err := db.Model(&entity.TicketAttachment{}).Count(&afterRows).Error; err != nil {
			t.Fatal(err)
		}
		if wantReject {
			if !errors.Is(err, ErrTicketImageModerationUnavailable) || afterRows != beforeRows {
				t.Fatalf("unavailable moderation must reject upload without a row: error=%v rows=%d->%d", err, beforeRows, afterRows)
			}
		} else if err != nil || afterRows != beforeRows+1 {
			t.Fatalf("valid upload must store exactly one attachment: error=%v rows=%d->%d", err, beforeRows, afterRows)
		}
		if wantField == "" {
			if calls.Load() != before {
				t.Fatal("a file above the direct limit must not reach the upstream")
			}
			return nil
		}
		if calls.Load() != before+1 {
			t.Fatal("each accepted channel branch must make exactly one upstream request")
		}
		var got suppliedImage
		select {
		case got = <-supplied:
		default:
			t.Fatal("supplier did not observe an image")
		}
		if got.field != wantField {
			t.Fatalf("supplier field=%q want %q", got.field, wantField)
		}
		mime, expected, err := safeTicketAttachmentImage(raw)
		if err != nil || !bytes.Equal(got.data, expected) || bytes.Contains(got.data, []byte(marker)) {
			t.Fatal("supplier did not get the exact normalized image bytes")
		}
		if got.field == "url" {
			if got.mediaType != mime {
				t.Fatalf("temporary relay type=%q want %q", got.mediaType, mime)
			}
			if _, _, err := TakeSensitiveImageRelay(got.token); !errors.Is(err, ErrSensitiveImageRelayUnavailable) {
				t.Fatal("temporary relay must expire immediately after review, even without a verdict")
			}
		}
		if !wantReject {
			var stored entity.TicketAttachment
			if err := db.Select("sha256", "byte_size").First(&stored, info.ID).Error; err != nil {
				t.Fatal(err)
			}
			if stored.SHA256 != HashSensitiveImage(got.data) || stored.ByteSize != int64(len(got.data)) {
				t.Fatal("stored attachment hash and size do not match the supplier's normalized bytes")
			}
			storedMIME, storedBytes, _, err := ReadTicketAttachmentWithDB(db, &entity.User{ID: 2, Role: "admin"}, info.ID)
			if err != nil || storedMIME != mime || !bytes.Equal(storedBytes, got.data) {
				t.Fatalf("normalized bytes must match the encrypted attachment after reading: error=%v", err)
			}
		}
		return got.data
	}
	configure := func(baseURL string) {
		t.Helper()
		if _, err := SetSensitiveImageRequestBaseURLWithDB(db, baseURL); err != nil {
			t.Fatal(err)
		}
	}

	fileSmall := check(small, "file", false)
	fileGIF := check(animation, "file", false)
	check(large, "", true)
	configure(upstream.URL)
	if !bytes.Equal(check(small, "url", false), fileSmall) {
		t.Fatal("configured URL altered compression for a small image")
	}
	check(large, "url", false)
	urlGIF := check(animation, "url", false)
	frames, err := gif.DecodeAll(bytes.NewReader(urlGIF))
	if err != nil || len(frames.Image) != 3 || len(frames.Delay) != 3 || frames.Delay[0] != 10 || !bytes.Equal(urlGIF, fileGIF) {
		t.Fatal("both channels must preserve the same full animated evidence")
	}
	omitVerdict.Store(true)
	check(small, "url", true)
	omitVerdict.Store(false)
	configure("")
	if !bytes.Equal(check(small, "file", false), fileSmall) {
		t.Fatal("clearing configuration did not restore the original direct payload")
	}
	check(large, "", true)
}

func d08LargePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2000, 2000))
	rng := rand.New(rand.NewPCG(8, 12))
	for offset := 0; offset < len(img.Pix); offset += 4 {
		color := rng.Uint32()
		img.Pix[offset], img.Pix[offset+1], img.Pix[offset+2], img.Pix[offset+3] = byte(color), byte(color>>8), byte(color>>16), 255
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}
