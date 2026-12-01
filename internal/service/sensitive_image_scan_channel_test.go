package service

import (
	"strings"
	"testing"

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
