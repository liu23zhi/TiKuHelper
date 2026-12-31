package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/uapi"
)

// 送检通道分流的接线测试。
//
// 这一层最容易「实现正确但没接上」：开关写了、函数写了，
// 但 fetchTicketAttachmentScan 没调用它，于是配置生效与否看不出来。
// 所以这里断言的是**实际构造出来的请求**，不是开关本身的读取。

// TestBuildImageNSFWRequestDefaultsToFile 默认（未配置域名）必须走 file 直传。
func TestBuildImageNSFWRequestDefaultsToFile(t *testing.T) {
	db := newTicketAttachmentTestDB(t)

	request, release, code := buildImageNSFWRequestWithDB(db, []byte("\x89PNGdata"), "image/png")
	if release != nil {
		t.Fatal("file 模式不应返回清理函数")
	}
	if code != "" {
		t.Fatalf("不应报错，实际 %s", code)
	}
	if request.URL != "" {
		t.Fatalf("默认不应走 url 模式，实际 %q", request.URL)
	}
	if len(request.Image) == 0 {
		t.Fatal("file 模式必须带上字节")
	}
	if request.ImageName != "ticket-attachment.png" {
		t.Fatalf("文件名不符: %q", request.ImageName)
	}
}

// TestBuildImageNSFWRequestRejectsOversizeInFileMode 直传模式下超限本地拒绝，不外呼。
//
// 判据是「返回了 SIZE_EXCEEDED 诊断码」而不是「返回了一个错误」：
// 调用方靠这个码区分「这张图不可能过」与「上游临时故障」。
func TestBuildImageNSFWRequestRejectsOversizeInFileMode(t *testing.T) {
	db := newTicketAttachmentTestDB(t)

	request, _, code := buildImageNSFWRequestWithDB(db, make([]byte, SensitiveImageDirectMaxBytes+1), "image/png")
	if code != imageSizeExceeded {
		t.Fatalf("超限应返回 %s，实际 %q", imageSizeExceeded, code)
	}
	if len(request.Image) != 0 || request.URL != "" {
		t.Fatal("被拒绝时不应构造出可发送的请求")
	}

	// 恰好等于上限必须放行（边界是闭区间）。
	if _, _, code := buildImageNSFWRequestWithDB(db, make([]byte, SensitiveImageDirectMaxBytes), "image/png"); code != "" {
		t.Fatalf("恰好等于上限应放行，实际 %q", code)
	}
}

// TestBuildImageNSFWRequestUsesURLModeWhenConfigured 配了域名就切 url 模式，且不再受大小限制。
func TestBuildImageNSFWRequestUsesURLModeWhenConfigured(t *testing.T) {
	db := newTicketAttachmentTestDB(t)
	if _, err := SetSensitiveImageRequestBaseURLWithDB(db, "http://guangzhou.zelly.cn:10086"); err != nil {
		t.Fatal(err)
	}

	// 用比直传上限大得多的字节：url 模式必须照样放行（上限交给上游）。
	big := make([]byte, SensitiveImageDirectMaxBytes*2)
	request, release, code := buildImageNSFWRequestWithDB(db, big, "image/png")
	if code != "" {
		t.Fatalf("url 模式不应因大小被拒，实际 %q", code)
	}
	if release == nil {
		t.Fatal("url 模式必须返回清理函数（否则中转 token 要等 TTL 才失效）")
	}
	defer release()

	if !strings.HasPrefix(request.URL, "http://guangzhou.zelly.cn:10086/api/public/sensitive-image-relay/") {
		t.Fatalf("地址前缀不符: %q", request.URL)
	}
	if len(request.Image) != 0 {
		t.Fatal("url 模式不得带字节（带了就重新受网关限制）")
	}
	// 地址里的 token 必须真的能在中转里取到对应字节。
	token := request.URL[strings.LastIndex(request.URL, "/")+1:]
	data, _, err := TakeSensitiveImageRelay(token)
	if err != nil {
		t.Fatalf("中转取不到 token 对应字节: %v", err)
	}
	if len(data) != len(big) {
		t.Fatalf("中转字节长度不符: %d != %d", len(data), len(big))
	}
}

// TestBuildImageNSFWRequestReleaseDropsToken release 之后 token 必须立刻失效。
func TestBuildImageNSFWRequestReleaseDropsToken(t *testing.T) {
	ResetSensitiveImageRelayForTest()
	defer ResetSensitiveImageRelayForTest()

	db := newTicketAttachmentTestDB(t)
	if _, err := SetSensitiveImageRequestBaseURLWithDB(db, "https://img.example.com"); err != nil {
		t.Fatal(err)
	}
	request, release, code := buildImageNSFWRequestWithDB(db, []byte("bytes"), "image/png")
	if code != "" {
		t.Fatalf("不应报错: %s", code)
	}
	token := request.URL[strings.LastIndex(request.URL, "/")+1:]
	release()
	if _, _, err := TakeSensitiveImageRelay(token); err == nil {
		t.Fatal("release 后 token 必须失效")
	}
}

// TestImageSizeExceededIsItsOwnDiagnosticCode 413/超限必须是独立诊断码。
//
// 之前 413 落到 SENSITIVE_IMAGE_UPSTREAM_4XX，运维看到的是「上游 4XX」，
// 与「参数错误」混在一起，看不出是尺寸问题。
func TestImageSizeExceededIsItsOwnDiagnosticCode(t *testing.T) {
	if imageSizeExceeded == imageUpstream4XX {
		t.Fatal("超限码不能与通用 4XX 相同")
	}
	if !strings.Contains(imageSizeExceeded, "SIZE") {
		t.Fatalf("超限码应能从字面看出是尺寸问题，实际 %q", imageSizeExceeded)
	}
	// 必须进白名单，否则管理端会把未知码当脏数据丢弃。
	found := false
	for _, code := range safeSensitiveImageDiagnosticCodes() {
		if code == imageSizeExceeded {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("超限码必须在 safeSensitiveImageDiagnosticCodes 白名单里")
	}
}

// TestBuildImageNSFWRequestNoDatabase 没有数据库时按默认走 file 模式，不 panic。
func TestBuildImageNSFWRequestNoDatabase(t *testing.T) {
	request, release, code := buildImageNSFWRequestWithDB(nil, []byte("x"), "image/png")
	if release != nil || code != "" {
		t.Fatal("无数据库时应安全回落到 file 模式")
	}
	if len(request.Image) == 0 {
		t.Fatal("应带上字节")
	}
	if uapi.MaxImageNSFWDirectBytes != SensitiveImageDirectMaxBytes {
		t.Fatal("常量应一致")
	}
}

func TestBuildImageNSFWRequestThreeModes(t *testing.T) {
	ResetSensitiveImageRelayForTest()
	defer ResetSensitiveImageRelayForTest()

	db := newTicketAttachmentTestDB(t)
	small := []byte("\x89PNGsmall")
	large := make([]byte, SensitiveImageDirectMaxBytes+1024)
	base := "http://guangzhou.zelly.cn:10086"

	// 1. file_first：小图走 file（不发布中转 token），大图自动走 url
	modeFirst := SensitiveImageTransferModeFileFirst
	if _, err := UpdateSensitiveImageChannelConfigWithDB(db, &modeFirst, &base); err != nil {
		t.Fatal(err)
	}
	reqSmall, relSmall, codeSmall := buildImageNSFWRequestWithDB(db, small, "image/png")
	if codeSmall != "" || relSmall != nil || reqSmall.URL != "" || len(reqSmall.Image) != len(small) {
		t.Fatalf("file_first 小图应走 file 直传: req=%+v rel=%v code=%q", reqSmall, relSmall != nil, codeSmall)
	}
	reqLarge, relLarge, codeLarge := buildImageNSFWRequestWithDB(db, large, "image/png")
	if codeLarge != "" || relLarge == nil || !strings.HasPrefix(reqLarge.URL, base+"/api/public/sensitive-image-relay/") || len(reqLarge.Image) != 0 {
		t.Fatalf("file_first 大图应自动转 url: req=%+v rel=%v code=%q", reqLarge, relLarge != nil, codeLarge)
	}
	relLarge()

	// 2. url_only：无论大小一律走 url
	if _, err := SetSensitiveImageTransferModeWithDB(db, SensitiveImageTransferModeURLOnly); err != nil {
		t.Fatal(err)
	}
	reqURLSmall, relURLSmall, codeURLSmall := buildImageNSFWRequestWithDB(db, small, "image/png")
	if codeURLSmall != "" || relURLSmall == nil || !strings.HasPrefix(reqURLSmall.URL, base+"/api/public/sensitive-image-relay/") || len(reqURLSmall.Image) != 0 {
		t.Fatalf("url_only 小图也必须走 url: req=%+v rel=%v code=%q", reqURLSmall, relURLSmall != nil, codeURLSmall)
	}
	relURLSmall()

	// 3. file_only（即使保留域名）：小图走 file，大图本地拦截 SENSITIVE_IMAGE_SIZE_EXCEEDED
	if _, err := SetSensitiveImageTransferModeWithDB(db, SensitiveImageTransferModeFileOnly); err != nil {
		t.Fatal(err)
	}
	reqFileOnlySmall, relFileOnlySmall, codeFileOnlySmall := buildImageNSFWRequestWithDB(db, small, "image/png")
	if codeFileOnlySmall != "" || relFileOnlySmall != nil || reqFileOnlySmall.URL != "" || len(reqFileOnlySmall.Image) != len(small) {
		t.Fatalf("file_only 小图应走 file: req=%+v rel=%v code=%q", reqFileOnlySmall, relFileOnlySmall != nil, codeFileOnlySmall)
	}
	reqFileOnlyLarge, relFileOnlyLarge, codeFileOnlyLarge := buildImageNSFWRequestWithDB(db, large, "image/png")
	if codeFileOnlyLarge != imageSizeExceeded || relFileOnlyLarge != nil || reqFileOnlyLarge.URL != "" || len(reqFileOnlyLarge.Image) != 0 {
		t.Fatalf("file_only 大图必须本地拒绝 SIZE_EXCEEDED: req=%+v code=%q", reqFileOnlyLarge, codeFileOnlyLarge)
	}
}

func TestFetchTicketAttachmentScanFileFirstFallsBackToURLOn413(t *testing.T) {
	ResetSensitiveImageRelayForTest()
	defer ResetSensitiveImageRelayForTest()

	db := newTicketAttachmentTestDB(t)
	modeFirst := SensitiveImageTransferModeFileFirst
	base := "http://guangzhou.zelly.cn:10086"
	if _, err := UpdateSensitiveImageChannelConfigWithDB(db, &modeFirst, &base); err != nil {
		t.Fatal(err)
	}

	var attempts atomic.Int32
	var seenFields []string
	var relayToken string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
		if len(r.MultipartForm.File["file"]) == 1 {
			seenFields = append(seenFields, "file")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = io.WriteString(w, "<html>413 Request Entity Too Large</html>")
			return
		}
		if urls := r.MultipartForm.Value["url"]; len(urls) == 1 {
			seenFields = append(seenFields, "url")
			relayToken = urls[0][strings.LastIndex(urls[0], "/")+1:]
			if data, ct, err := TakeSensitiveImageRelay(relayToken); err != nil || string(data) != "small-payload" || ct != "image/png" {
				t.Errorf("fallback relay mismatch: err=%v ct=%q len=%d", err, ct, len(data))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"is_nsfw":false,"suggestion":"pass","risk_level":"low","inference_time_ms":42.5}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	withTicketAttachmentNSFWURL(t, server.URL)

	trace := startImageDetectionTrace("test", HashSensitiveImage([]byte("small-payload")), "image/png", 13, 1, 1)
	scan, _, code := fetchTicketAttachmentScan(context.Background(), db, imageFixtureKey, trace, []byte("small-payload"), "image/png", 5*time.Second)
	if code != "" || scan.State != entity.TicketAttachmentScanApproved {
		t.Fatalf("file_first 遭遇网关 413 后回退 url 应成功: scan=%+v code=%q", scan, code)
	}
	if attempts.Load() != 2 || strings.Join(seenFields, "->") != "file->url" {
		t.Fatalf("期望先 file 后 url 回退，实际 attempts=%d fields=%v", attempts.Load(), seenFields)
	}
	if _, _, err := TakeSensitiveImageRelay(relayToken); err == nil {
		t.Fatal("回退 url 完成后中转 token 必须立即失效")
	}
}
