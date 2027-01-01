package controller

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
)

func sensitiveImageChannelRouter(actor *entity.User) *gin.Engine {
	router := gin.New()
	auth := func(c *gin.Context) {
		if actor != nil {
			c.Set("user", actor)
		}
	}
	router.GET("/api/sensitive-image/request-base-url", auth, middleware.RequireAdmin, SensitiveImageRequestBaseURLStatus)
	router.POST("/api/sensitive-image/request-base-url", auth, middleware.RequireAdmin, SensitiveImageRequestBaseURLUpdate)
	router.GET("/api/public/sensitive-image-relay/:token", PublicSensitiveImageRelay)
	return router
}

func TestSensitiveImageChannelThreeModesControllerAndRelay(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.ResetSensitiveImageRelayForTest()
	defer service.ResetSensitiveImageRelayForTest()

	db := newSensitiveImageControllerTestDB(t)
	installSensitiveImageAdminTestDB(t, db)
	admin := sensitiveImageSeedActor(t, db, 10, "admin")
	user := sensitiveImageSeedActor(t, db, 11, "user")

	// 非管理员拒绝
	nonAdminRec := sensitiveImageRequest(sensitiveImageChannelRouter(&user), http.MethodGet, "/api/sensitive-image/request-base-url", "")
	if nonAdminRec.Code != http.StatusForbidden {
		t.Fatalf("非管理员期望 403，实际 %d", nonAdminRec.Code)
	}

	router := sensitiveImageChannelRouter(&admin)

	// 默认状态：file_only + urlMode=false
	rec := sensitiveImageRequest(router, http.MethodGet, "/api/sensitive-image/request-base-url", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET 默认状态失败: %d %s", rec.Code, rec.Body.String())
	}
	var state struct {
		RequestBaseURL string `json:"requestBaseUrl"`
		TransferMode   string `json:"transferMode"`
		URLMode        bool   `json:"urlMode"`
		DirectMaxBytes int    `json:"directMaxBytes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.TransferMode != service.SensitiveImageTransferModeFileOnly || state.URLMode || state.RequestBaseURL != "" {
		t.Fatalf("默认配置异常: %+v", state)
	}

	// 未配域名切 file_first / url_only 返回 400
	for _, mode := range []string{"file_first", "url_only"} {
		bad := sensitiveImageRequest(router, http.MethodPost, "/api/sensitive-image/request-base-url", `{"transferMode":"`+mode+`"}`)
		if bad.Code != http.StatusBadRequest {
			t.Fatalf("无域名切 %s 期望 400，实际 %d %s", mode, bad.Code, bad.Body.String())
		}
	}

	// 非法模式返回 400
	badMode := sensitiveImageRequest(router, http.MethodPost, "/api/sensitive-image/request-base-url", `{"transferMode":"auto"}`)
	if badMode.Code != http.StatusBadRequest {
		t.Fatalf("非法模式期望 400，实际 %d", badMode.Code)
	}

	// 切换到 file_first + 合法域名
	rec = sensitiveImageRequest(router, http.MethodPost, "/api/sensitive-image/request-base-url",
		`{"transferMode":"file_first","requestBaseUrl":"http://guangzhou.zelly.cn:10086/"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("保存 file_first 失败: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.TransferMode != service.SensitiveImageTransferModeFileFirst || !state.URLMode || state.RequestBaseURL != "http://guangzhou.zelly.cn:10086" {
		t.Fatalf("file_first 响应不符: %+v", state)
	}

	// file_first 下公开中转可用
	token, err := service.PublishSensitiveImageRelay([]byte("png-bytes"), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	relayRec := sensitiveImageRequest(router, http.MethodGet, "/api/public/sensitive-image-relay/"+token, "")
	if relayRec.Code != http.StatusOK || relayRec.Body.String() != "png-bytes" {
		t.Fatalf("file_first 中转应可取图: %d %q", relayRec.Code, relayRec.Body.String())
	}

	// 仅切 transferMode 到 url_only（保留域名），中转保持可用
	rec = sensitiveImageRequest(router, http.MethodPost, "/api/sensitive-image/request-base-url", `{"transferMode":"url_only"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("切 url_only 失败: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.TransferMode != service.SensitiveImageTransferModeURLOnly || !state.URLMode || state.RequestBaseURL != "http://guangzhou.zelly.cn:10086" {
		t.Fatalf("url_only 响应不符: %+v", state)
	}

	// 切到 file_only（保留域名），公开中转立即返回 404
	rec = sensitiveImageRequest(router, http.MethodPost, "/api/sensitive-image/request-base-url", `{"transferMode":"file_only"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("切 file_only 失败: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.TransferMode != service.SensitiveImageTransferModeFileOnly || state.URLMode || state.RequestBaseURL != "http://guangzhou.zelly.cn:10086" {
		t.Fatalf("file_only 应保留域名并关闭 urlMode: %+v", state)
	}
	relayRec = sensitiveImageRequest(router, http.MethodGet, "/api/public/sensitive-image-relay/"+token, "")
	if relayRec.Code != http.StatusNotFound {
		t.Fatalf("file_only 下中转必须立即 404，实际 %d", relayRec.Code)
	}
}
