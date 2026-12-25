package controller

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
)

// AdminDiagnosticDeviceStatus 只读汇总服务端回执和已授权、未过期的 D04
// 客户端状态。服务端回执优先；没有可用证据时不凭空生成设备行。
func AdminDiagnosticDeviceStatus(c *gin.Context) {
	raw := c.Query("user_id")
	owner, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || owner < 1 {
		// 与 diagnosticReceiptFilter 的口径一致：非法 user_id 直接 400，
		// 不静默当成「查所有人」——那是一次越权读取。
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_filter"})
		return
	}
	rows, err := extensionLogFiles.DeviceStatus(c.Request.Context(), int32(owner))
	if err != nil {
		diagnosticReceiptError(c, err)
		return
	}
	// 空结果统一成 [] 而不是 null：前端对 null 做 .map 会炸，
	// 而「这个用户一台设备都没有」本身是正常结果，不该走错误分支。
	if rows == nil {
		rows = []extensionlogs.DeviceDiagnosticStatus{}
	}
	c.Header("Cache-Control", "no-store")
	payload := gin.H{"devices": rows}
	if names, lookupErr := service.LookupUsernamesWithDB(diagnosticDB(), []int32{int32(owner)}); lookupErr == nil && names[int32(owner)] != "" {
		payload["username"] = names[int32(owner)]
	}
	c.JSON(http.StatusOK, payload)
}
