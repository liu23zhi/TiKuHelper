package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
)

// UploadClientStatusReport 接收客户端「只报状态、不报内容」的上报（D04 阶段 (b)）。
//
// # 为什么不新开一套鉴权
//
// diagnosticGrant 已经串好了整条链：TLS → Bearer → 模式合法 → 考试模式的
// identity/proof 配套 → WithDiagnosticConsent（协议的版本、哈希、设备同意、
// owner 一致性）。重写一遍只会漏掉其中某一项，而漏掉 consent 就等于让
// 未同意的客户端也能往服务端写东西。
//
// # 为什么这条通道刻意只有两个字段
//
// 它要回答的唯一问题是「你现在还有多少没传出去」。任何日志正文、事件名、
// 错误堆栈都不属于这条通道 —— 那会让它变成第二条诊断上传管道，
// 绕过协议同意的字段白名单（白名单是逐字审过的，见协议正文）。
//
// # 请求体
//
//	{"queued_batches": 3, "last_error": "network.timeout"}
//
// 用 DisallowUnknownFields：多一个字段就 400。宁可让新客户端在联调期报错，
// 也不要让某个版本悄悄塞进来的字段被静默接受、从此变成事实上的契约。
func UploadClientStatusReport(c *gin.Context) {
	var report extensionlogs.ClientStatusReport
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&report); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_status_report"})
		return
	}
	// 设备 ID 是上报的目标。它不放在 body 里而放在 query：
	// body 的形状要保持极简（两个字段），而 device_id 与 mode 一样属于
	// 「路由参数」性质的东西，与既有的 diagnosticReceiptFilter 口径一致。
	device := strings.TrimSpace(c.Query("device_id"))
	if device == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": "missing_device_id"})
		return
	}
	var saved bool
	err, ok := diagnosticGrant(c, c.Query("mode"), func(owner int32) error {
		if e := extensionLogFiles.AppendClientStatusReport(owner, device, report); e != nil {
			return e
		}
		saved = true
		return nil
	})
	if !ok {
		return
	}
	if errors.Is(err, service.ErrAgreementProof) {
		c.JSON(http.StatusUnauthorized, gin.H{"code": "proof_required"})
		return
	}
	if errors.Is(err, service.ErrDiagnosticConsent) {
		// 422 而不是 403：语义是「凭据有效但当前同意状态不满足」，
		// 与既有的 DiagnosticReceiptPolicy 保持一致。
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "consent_required"})
		return
	}
	if errors.Is(err, extensionlogs.ErrClientStatusReport) {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_status_report"})
		return
	}
	if err != nil {
		diagnosticWriteError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"accepted": saved})
}
