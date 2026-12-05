package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func AdminUserScriptEscrows(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	if !isAdminUser(&operator) {
		c.JSON(http.StatusForbidden, gin.H{"message": "无权限查看用户脚本冻结金额"})
		return
	}
	ownerID, ok := adminEscrowID(c, "id")
	if !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	db := scriptDB()
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "脚本暂不可用"})
		return
	}
	items, err := service.ListAdminUserScriptEscrowsWithDB(db.WithContext(c.Request.Context()), operator, ownerID)
	if err != nil {
		writeAdminScriptEscrowError(c, err, "获取用户脚本冻结金额失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func AdminTransferUserScriptEscrow(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	if !isAdminUser(&operator) {
		c.JSON(http.StatusForbidden, gin.H{"message": "无权限调整用户脚本冻结金额"})
		return
	}
	ownerID, ok := adminEscrowID(c, "id")
	if !ok {
		return
	}
	scriptID, ok := adminEscrowID(c, "scriptId")
	if !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	var input service.AdminScriptEscrowTransferInput
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || decoder.Decode(&struct{}{}) != io.EOF {
		writeAdminScriptEscrowError(c, service.ErrScriptEscrowInvalid, "调整用户脚本冻结金额失败")
		return
	}
	db := scriptDB()
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "脚本暂不可用"})
		return
	}
	input.ClientIP = c.ClientIP()
	result, err := service.TransferAdminScriptEscrowWithDB(db.WithContext(c.Request.Context()), operator, ownerID, scriptID, input, c.GetHeader("Idempotency-Key"))
	if err != nil {
		writeAdminScriptEscrowError(c, err, "调整用户脚本冻结金额失败")
		return
	}
	c.JSON(http.StatusOK, result)
}

func adminEscrowID(c *gin.Context, param string) (int32, bool) {
	id, err := strconv.ParseInt(c.Param(param), 10, 32)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "用户或脚本参数无效"})
		return 0, false
	}
	return int32(id), true
}

func writeAdminScriptEscrowError(c *gin.Context, err error, fallback string) {
	switch {
	case errors.Is(err, service.ErrScriptEscrowConflict), errors.Is(err, service.ErrScriptEscrowClosePending):
		c.JSON(http.StatusConflict, gin.H{"code": "SCRIPT_ESCROW_CONFLICT", "message": "冻结金状态已变化，或脚本正在运行、结算或不支持调整；请刷新核对。"})
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, service.ErrScriptEscrowMissing):
		c.JSON(http.StatusNotFound, gin.H{"message": "未找到用户或脚本冻结金"})
	default:
		writeScriptError(c, err, fallback)
	}
}
