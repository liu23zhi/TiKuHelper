package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// AdminDiagnosticDeviceStatus 的参数校验（D04 阶段 (a)）。
//
// 为什么这条必须单独测：路由层的匿名 401 走的是 RequireAdmin 中间件，
// 和本函数一行关系都没有。真正属于本函数的行为只有两件事：
//   - 非法 / 缺失 user_id → 400，且**不能**被当成「查所有人」；
//   - 合法 user_id → 200，且 `devices` 字段是数组（空也要是 `[]` 而不是 null）。
//
// 第二条尤其容易做错：Go 里 nil slice 序列化成 `null`，前端对 null 调用
// .map 会直接抛异常。用匿名 struct 造空数组更糟 —— 类型与真实返回不一致，
// 一旦真实路径加了字段，假数组不会跟着变。
func TestAdminDiagnosticDeviceStatusRejectsInvalidUserID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, raw := range []string{"", "0", "-1", "abc", "1.5", "99999999999999999999"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/extension-logs/receipts/device-status?user_id="+raw, nil)
		AdminDiagnosticDeviceStatus(c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("user_id=%q got %d, want 400 (must not fall back to querying every user)", raw, w.Code)
		}
	}
}

// 合法但无数据的用户 → 200 + devices 是空数组，不是 null。
//
// 这条不依赖 receipt journal（那需要磁盘权限位），因此能在任何平台真实执行：
// 它断言的是**响应形状**，不是聚合结果 —— 聚合结果由 extensionlogs 的
// TestSummarizeDeviceStatus* 覆盖。
func TestAdminDiagnosticDeviceStatusReturnsEmptyArrayNotNull(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/admin/extension-logs/receipts/device-status?user_id=987654", nil)

	AdminDiagnosticDeviceStatus(c)

	if w.Code != http.StatusOK && w.Code != http.StatusServiceUnavailable {
		// 日志存储未初始化时允许 503（diagnosticReceiptError 的既有口径），
		// 但绝不允许 400 或 500：前者说明参数校验误判，后者说明实现崩了。
		t.Fatalf("status = %d, want 200 or 503: %s", w.Code, w.Body.String())
	}
	if w.Code != http.StatusOK {
		return
	}
	var body struct {
		Devices []json.RawMessage `json:"devices"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v (%s)", err, w.Body.String())
	}
	if body.Devices == nil {
		t.Fatalf("devices must be [] not null: %s", w.Body.String())
	}
	if len(body.Devices) != 0 {
		t.Fatalf("devices = %d, want 0 for an unknown user: %s", len(body.Devices), w.Body.String())
	}
}
