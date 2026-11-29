package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
)

// TODO.md §16.4 第一项在 HTTP 层的接线：规则动作必须能从请求体传进来。
//
// 为什么要有这一层用例：服务层校验已经有用例覆盖，但如果 handler 的绑定结构体
// 漏了字段，请求里的 action 会被**静默丢弃** —— 服务层永远收到空串、
// 规范化成 manual，界面显示「已设为自动批准」而实际仍在等人工。
// 这类「helper 算对了但值丢了」只能靠端到端断言抓。
func TestReviewRebateRuleActionRoundTripOverHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newReviewRebateControllerTestDB(t)
	program, _ := seedReviewRebateControllerProgram(t, db)
	admin := seedReviewRebateControllerUser(t, db, 642, "rr-action-admin", "admin")
	installReviewRebateTestDB(t, db)

	actor := admin
	router := reviewRebateControllerRouter(&actor)
	send := func(method, target, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, target, strings.NewReader(body))
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder
	}

	// ① 不传 action → manual（默认不允许自动发钱）。
	out := send(http.MethodPost, "/admin/review-rebate/rules",
		fmt.Sprintf(`{"programId":%d,"minStars":1,"maxStars":3,"minContentScore":1,"maxContentScore":5,"amount":0.1}`, program.ID))
	if out.Code != http.StatusCreated {
		t.Fatalf("create without action status=%d: %s", out.Code, out.Body.String())
	}
	var manual entity.ReviewRebateRule
	if err := json.Unmarshal(out.Body.Bytes(), &manual); err != nil {
		t.Fatalf("decode created rule: %v", err)
	}
	if manual.Action != entity.ReviewRebateRuleActionManual {
		t.Fatalf("action = %q, want manual when the request omits it", manual.Action)
	}

	// ② action=reject 但没有理由 → 400（理由缺失必须被拒绝，不能落成空理由的自动驳回）。
	out = send(http.MethodPost, "/admin/review-rebate/rules",
		fmt.Sprintf(`{"programId":%d,"minStars":1,"maxStars":2,"minContentScore":1,"maxContentScore":3,"amount":0,"action":"reject"}`, program.ID))
	if out.Code != http.StatusBadRequest {
		t.Fatalf("reject without reason status=%d, want 400: %s", out.Code, out.Body.String())
	}

	// ③ action=reject + 理由 → 201，且两个字段都真的落库。
	out = send(http.MethodPost, "/admin/review-rebate/rules",
		fmt.Sprintf(`{"programId":%d,"minStars":1,"maxStars":2,"minContentScore":1,"maxContentScore":3,"amount":0,"action":"reject","rejectReason":"截图与评价内容不一致"}`, program.ID))
	if out.Code != http.StatusCreated {
		t.Fatalf("reject with reason status=%d: %s", out.Code, out.Body.String())
	}
	var rejected entity.ReviewRebateRule
	if err := json.Unmarshal(out.Body.Bytes(), &rejected); err != nil {
		t.Fatalf("decode reject rule: %v", err)
	}
	if rejected.Action != entity.ReviewRebateRuleActionReject || rejected.RejectReason != "截图与评价内容不一致" {
		t.Fatalf("reject rule = %q / %q, want reject / 截图与评价内容不一致", rejected.Action, rejected.RejectReason)
	}

	// ④ PUT 把人工规则改成自动批准 → 回读 approve。
	out = send(http.MethodPut, fmt.Sprintf("/admin/review-rebate/rules/%d", manual.ID), `{"action":"approve"}`)
	if out.Code != http.StatusOK {
		t.Fatalf("switch to approve status=%d: %s", out.Code, out.Body.String())
	}
	var updated entity.ReviewRebateRule
	if err := json.Unmarshal(out.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated rule: %v", err)
	}
	if updated.Action != entity.ReviewRebateRuleActionApprove {
		t.Fatalf("action after PUT = %q, want approve", updated.Action)
	}

	// ⑤ 列表接口必须把动作下发（否则管理页无法显示/编辑）。
	out = send(http.MethodGet, fmt.Sprintf("/admin/review-rebate/rules?programId=%d", program.ID), "")
	if out.Code != http.StatusOK {
		t.Fatalf("list rules status=%d", out.Code)
	}
	var listed struct {
		Data []entity.ReviewRebateRule `json:"data"`
	}
	if err := json.Unmarshal(out.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode rule list: %v", err)
	}
	found := false
	for _, rule := range listed.Data {
		if rule.ID == rejected.ID {
			found = true
			if rule.Action != entity.ReviewRebateRuleActionReject || rule.RejectReason != "截图与评价内容不一致" {
				t.Fatalf("listed rule = %q / %q, want reject / 截图与评价内容不一致", rule.Action, rule.RejectReason)
			}
		}
	}
	if !found {
		t.Fatal("created reject rule must appear in the admin list")
	}
}

// TODO.md §16.5：通知配置的 HTTP 契约。
//
// 两个必须钉住的点：
//  1. 非法地址是**用户输入错误**，必须是 400（不是 500）——否则界面只能显示
//     「保存失败」，运营不知道是自己填错了还是服务坏了；
//  2. 保存成功后响应里的 webhookUrl 必须为空（凭据不回传），只给掩码。
func TestReviewRebateNotifySettingsContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newReviewRebateControllerTestDB(t)
	admin := seedReviewRebateControllerUser(t, db, 643, "rr-notify-admin", "admin")
	installReviewRebateTestDB(t, db)

	actor := admin
	router := reviewRebateControllerRouter(&actor)
	send := func(method, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "/admin/review-rebate/notifications", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder
	}

	out := send(http.MethodPut, `{"enabled":true,"webhookUrl":"https://example.com/not-a-wecom-robot"}`)
	if out.Code != http.StatusBadRequest {
		t.Fatalf("invalid webhook status=%d, want 400: %s", out.Code, out.Body.String())
	}

	out = send(http.MethodPut, `{"enabled":true,"webhookUrl":"https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=11111111-2222-3333-4444-555555555555"}`)
	if out.Code != http.StatusOK {
		t.Fatalf("valid webhook status=%d: %s", out.Code, out.Body.String())
	}
	var saved struct {
		Enabled    bool   `json:"enabled"`
		Configured bool   `json:"configured"`
		WebhookURL string `json:"webhookUrl"`
		Preview    string `json:"preview"`
	}
	if err := json.Unmarshal(out.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if !saved.Enabled || !saved.Configured {
		t.Fatalf("settings = %+v, want enabled + configured", saved)
	}
	if saved.WebhookURL != "" {
		t.Fatalf("webhookUrl = %q, want empty (credential must not round-trip)", saved.WebhookURL)
	}
	if saved.Preview == "" {
		t.Fatal("preview must carry the masked form")
	}

	out = send(http.MethodGet, "")
	if out.Code != http.StatusOK {
		t.Fatalf("read settings status=%d", out.Code)
	}
}
