package controller

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
)

// AdminDiagnosticDeviceStatus 返回某用户名下设备的诊断回执汇总（D04 阶段 (a)）。
//
// 为什么需要这个接口：已有的 receipts 列表是**按事件**逐条的，管理员要看
// 「这台机器到底有没有在传」得自己翻几页去数。本接口把它压成每个设备一行。
//
// 这是只读视图：不写任何东西、不改策略、不触发上传。
//
// ⚠️ 状态语义（必须与 extensionlogs 那张表一致）：
//   - received —— 服务端有已持久化的回执；
//   - none / unknown —— 本层**不产出**，留给调用方：服务端没有回执时这里
//     返回空数组，而不是给每台设备编一个状态。原因见 extensionlogs.DeviceStatus
//     的注释：凭空造行会让管理端列出根本不存在的硬件。
//
// 缺的那一态是「待上传」——它只有客户端知道，等 (b) 通道落地后再加。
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
	c.JSON(http.StatusOK, gin.H{"devices": rows})
}
