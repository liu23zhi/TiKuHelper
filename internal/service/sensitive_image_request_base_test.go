package service

import (
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/uapi"
	"gorm.io/gorm"
)

// newRequestBaseTestDB 建一个带 system_settings 的最小内存库。
func newRequestBaseTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return newTicketAttachmentTestDB(t)
}

func TestSensitiveImageRequestBaseURLRoundTrip(t *testing.T) {
	db := newRequestBaseTestDB(t)

	// 默认必须是空 = file 直传。这条是「默认不改变任何现有行为」的钉子。
	if got := GetSensitiveImageRequestBaseURLWithDB(db); got != "" {
		t.Fatalf("默认应为空，实际 %q", got)
	}
	if SensitiveImageUsesURLModeWithDB(db) {
		t.Fatal("默认不应判定为 url 模式")
	}
	if got := SensitiveImageDirectLimitWithDB(db); got != SensitiveImageDirectMaxBytes {
		t.Fatalf("默认直传上限应为 %d，实际 %d", SensitiveImageDirectMaxBytes, got)
	}

	// 写入一个带末尾斜杠的值，必须被规范化。
	saved, err := SetSensitiveImageRequestBaseURLWithDB(db, "  http://guangzhou.zelly.cn:10086/  ")
	if err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	if saved != "http://guangzhou.zelly.cn:10086" {
		t.Fatalf("规范化结果错误: %q", saved)
	}
	if !SensitiveImageUsesURLModeWithDB(db) {
		t.Fatal("配置后应判定为 url 模式")
	}
	// url 模式取消本地大小上限：返回 0 的语义是「不限」。
	if got := SensitiveImageDirectLimitWithDB(db); got != 0 {
		t.Fatalf("url 模式下直传上限应为 0（不限），实际 %d", got)
	}
}

func TestSensitiveImageRequestBaseURLRejectsInvalid(t *testing.T) {
	db := newRequestBaseTestDB(t)

	cases := []struct{ name, value string }{
		{"no_scheme", "guangzhou.zelly.cn:10086"},
		{"bad_scheme", "ftp://guangzhou.zelly.cn"},
		{"with_path", "http://guangzhou.zelly.cn:10086/api"},
		{"with_query", "http://guangzhou.zelly.cn:10086?a=1"},
		{"with_userinfo", "http://user:pass@guangzhou.zelly.cn"},
		{"no_host", "http://"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := SetSensitiveImageRequestBaseURLWithDB(db, tc.value); err == nil {
				t.Fatalf("应当拒绝 %q", tc.value)
			}
			// 拒绝之后配置必须保持原值（这里是空），不能留下半截写入。
			if got := GetSensitiveImageRequestBaseURLWithDB(db); got != "" {
				t.Fatalf("非法输入不应改变配置，实际 %q", got)
			}
		})
	}
}

// TestSensitiveImageRequestBaseURLEmptyClears 空串是合法的「关闭」操作。
func TestSensitiveImageRequestBaseURLEmptyClears(t *testing.T) {
	db := newRequestBaseTestDB(t)
	if _, err := SetSensitiveImageRequestBaseURLWithDB(db, "https://img.example.com"); err != nil {
		t.Fatal(err)
	}
	if !SensitiveImageUsesURLModeWithDB(db) {
		t.Fatal("前置失败：应已启用 url 模式")
	}
	if _, err := SetSensitiveImageRequestBaseURLWithDB(db, ""); err != nil {
		t.Fatalf("清空应当成功: %v", err)
	}
	if SensitiveImageUsesURLModeWithDB(db) {
		t.Fatal("清空后应回到 file 直传")
	}
}

// TestSensitiveImageDirectMaxBytesMatchesUAPI 两处常量必须是同一个值。
//
// 变异判据：把 service 里改回字面量 10*1024*1024（少减 1 KiB）→ 本用例仍绿，
// 因为两边都引用 uapi；真正能抓的是「service 不再引用 uapi 常量」这件事，
// 由编译期（无 uapi 引用会报未使用导入）与本断言共同守住。
func TestSensitiveImageDirectMaxBytesMatchesUAPI(t *testing.T) {
	if SensitiveImageDirectMaxBytes != uapi.MaxImageNSFWDirectBytes {
		t.Fatalf("service=%d uapi=%d 必须一致", SensitiveImageDirectMaxBytes, uapi.MaxImageNSFWDirectBytes)
	}
	// 实测边界：总 body 10,485,760 通过。文件本体上限必须留够信封余量。
	if SensitiveImageDirectMaxBytes >= 10*1024*1024 {
		t.Fatalf("上限 %d 没给 multipart 信封留余量", SensitiveImageDirectMaxBytes)
	}
	if SensitiveImageDirectMaxBytes < 10*1024*1024-8*1024 {
		t.Fatalf("上限 %d 余量过大，会白丢可用空间", SensitiveImageDirectMaxBytes)
	}
}

// TestSensitiveImageRelayLifecycle 覆盖中转的三条边界：读得到、次数上限、释放即失效。
func TestSensitiveImageRelayLifecycle(t *testing.T) {
	ResetSensitiveImageRelayForTest()
	defer ResetSensitiveImageRelayForTest()

	payload := []byte("fake-image-bytes")
	token, err := PublishSensitiveImageRelay(payload, "image/png")
	if err != nil {
		t.Fatalf("发布失败: %v", err)
	}
	if len(token) != 64 {
		t.Fatalf("token 应为 32 字节十六进制（64 字符），实际 %d", len(token))
	}
	if strings.ContainsAny(token, "0123456789abcdef") == false {
		t.Fatalf("token 不是十六进制: %q", token)
	}

	// 前 sensitiveImageRelayMaxReads 次应都能读到（上游可能 HEAD 一次再 GET）。
	for i := 0; i < sensitiveImageRelayMaxReads; i++ {
		data, contentType, err := TakeSensitiveImageRelay(token)
		if err != nil {
			t.Fatalf("第 %d 次读取失败: %v", i+1, err)
		}
		if string(data) != string(payload) || contentType != "image/png" {
			t.Fatalf("第 %d 次读取内容不符", i+1)
		}
	}
	// 超出次数上限必须失效（这是防「token 被长期复用」的唯一闸门）。
	if _, _, err := TakeSensitiveImageRelay(token); err == nil {
		t.Fatal("超过读取次数上限后必须失效")
	}

	// 释放后立即可失效，不必等 TTL。
	token2, err := PublishSensitiveImageRelay(payload, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	ReleaseSensitiveImageRelay(token2)
	if _, _, err := TakeSensitiveImageRelay(token2); err == nil {
		t.Fatal("释放后必须立即失效")
	}
}

// TestSensitiveImageRelayRejectsUnknownToken 未发布过的 token 一律不可用。
func TestSensitiveImageRelayRejectsUnknownToken(t *testing.T) {
	ResetSensitiveImageRelayForTest()
	defer ResetSensitiveImageRelayForTest()
	for _, token := range []string{"", "deadbeef", strings.Repeat("a", 64)} {
		if _, _, err := TakeSensitiveImageRelay(token); err == nil {
			t.Fatalf("未知 token %q 不应可用", token)
		}
	}
}

// TestSensitiveImageRelayCopiesBytes 发布后调用方复用缓冲区不能篡改中转内容。
func TestSensitiveImageRelayCopiesBytes(t *testing.T) {
	ResetSensitiveImageRelayForTest()
	defer ResetSensitiveImageRelayForTest()

	buf := []byte("original")
	token, err := PublishSensitiveImageRelay(buf, "image/png")
	if err != nil {
		t.Fatal(err)
	}
	copy(buf, []byte("mutated!"))
	data, _, err := TakeSensitiveImageRelay(token)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "original" {
		t.Fatalf("中转必须持有拷贝，实际 %q", string(data))
	}
}

// TestSensitiveImageRelayAddress url 模式下拼出的地址必须能被上游直接抓。
func TestSensitiveImageRelayAddress(t *testing.T) {
	if got := SensitiveImageRelayAddress("http://guangzhou.zelly.cn:10086", "abc"); got != "http://guangzhou.zelly.cn:10086/api/public/sensitive-image-relay/abc" {
		t.Fatalf("地址拼接错误: %q", got)
	}
	// 末尾斜杠、空值都要处理干净。
	if got := SensitiveImageRelayAddress("http://h/", "abc"); got != "http://h/api/public/sensitive-image-relay/abc" {
		t.Fatalf("末尾斜杠未处理: %q", got)
	}
	if got := SensitiveImageRelayAddress("", "abc"); got != "" {
		t.Fatalf("空前缀应返回空地址，实际 %q", got)
	}
	if got := SensitiveImageRelayAddress("http://h", ""); got != "" {
		t.Fatalf("空 token 应返回空地址，实际 %q", got)
	}
}

func TestSensitiveImageTransferModeSwitching(t *testing.T) {
	db := newRequestBaseTestDB(t)

	// 默认仅 file
	cfg := GetSensitiveImageChannelConfigWithDB(db)
	if cfg.TransferMode != SensitiveImageTransferModeFileOnly || cfg.URLMode || cfg.RequestBaseURL != "" {
		t.Fatalf("默认通道配置不符: %+v", cfg)
	}

	// 无域名时切 file_first / url_only 必须拒绝，不写半截配置
	for _, mode := range []string{SensitiveImageTransferModeFileFirst, SensitiveImageTransferModeURLOnly} {
		if _, err := SetSensitiveImageTransferModeWithDB(db, mode); err == nil {
			t.Fatalf("无域名时切到 %s 必须失败", mode)
		}
	}
	if _, err := SetSensitiveImageTransferModeWithDB(db, "bogus"); err == nil {
		t.Fatal("非法模式必须失败")
	}

	// 原子切到 file_first + 合法域名
	modeFileFirst := SensitiveImageTransferModeFileFirst
	rawBase := "  http://guangzhou.zelly.cn:10086/ "
	saved, err := UpdateSensitiveImageChannelConfigWithDB(db, &modeFileFirst, &rawBase)
	if err != nil {
		t.Fatalf("切到 file_first 失败: %v", err)
	}
	if saved.TransferMode != SensitiveImageTransferModeFileFirst || saved.RequestBaseURL != "http://guangzhou.zelly.cn:10086" || !saved.URLMode {
		t.Fatalf("file_first 配置异常: %+v", saved)
	}
	if got := SensitiveImageDirectLimitWithDB(db); got != 0 {
		t.Fatalf("file_first 下总体上限应为 0（超限转 url），实际 %d", got)
	}

	// 仅传 transferMode 切到 url_only，保留域名
	saved, err = SetSensitiveImageTransferModeWithDB(db, SensitiveImageTransferModeURLOnly)
	if err != nil {
		t.Fatalf("切到 url_only 失败: %v", err)
	}
	if saved.TransferMode != SensitiveImageTransferModeURLOnly || saved.RequestBaseURL != "http://guangzhou.zelly.cn:10086" || !saved.URLMode {
		t.Fatalf("url_only 配置异常: %+v", saved)
	}

	// 切到 file_only：保留已填域名，但立即关闭中转路由与放开上限
	saved, err = SetSensitiveImageTransferModeWithDB(db, SensitiveImageTransferModeFileOnly)
	if err != nil {
		t.Fatalf("切到 file_only 失败: %v", err)
	}
	if saved.TransferMode != SensitiveImageTransferModeFileOnly || saved.RequestBaseURL != "http://guangzhou.zelly.cn:10086" || saved.URLMode {
		t.Fatalf("file_only 应保留域名但关闭 urlMode: %+v", saved)
	}
	if SensitiveImageUsesURLModeWithDB(db) {
		t.Fatal("file_only 时 SensitiveImageUsesURLModeWithDB 必须返回 false")
	}
	if got := SensitiveImageDirectLimitWithDB(db); got != SensitiveImageDirectMaxBytes {
		t.Fatalf("file_only 下上限应恢复直传上限 %d，实际 %d", SensitiveImageDirectMaxBytes, got)
	}

	// 依靠保留的域名直接切回 file_first
	saved, err = SetSensitiveImageTransferModeWithDB(db, SensitiveImageTransferModeFileFirst)
	if err != nil {
		t.Fatalf("保留域名切回 file_first 失败: %v", err)
	}
	if saved.TransferMode != SensitiveImageTransferModeFileFirst || !saved.URLMode {
		t.Fatalf("切回 file_first 异常: %+v", saved)
	}

	// 清空域名自动回落 file_only
	if _, err := SetSensitiveImageRequestBaseURLWithDB(db, ""); err != nil {
		t.Fatalf("清空域名失败: %v", err)
	}
	cfg = GetSensitiveImageChannelConfigWithDB(db)
	if cfg.TransferMode != SensitiveImageTransferModeFileOnly || cfg.URLMode || cfg.RequestBaseURL != "" {
		t.Fatalf("清空域名后应回到 file_only: %+v", cfg)
	}
}
