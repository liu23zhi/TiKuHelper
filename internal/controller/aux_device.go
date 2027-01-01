package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

func AdminGetAuxDevicePolicy(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	policy, err := service.GetAuxDevicePolicyWithDB(scriptDB())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "读取辅助设备授权策略失败"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, policy)
}

func AdminUpdateAuxDevicePolicy(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	var body struct {
		AuthMode string `json:"authMode"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	policy, err := service.UpdateAuxDevicePolicyWithDB(scriptDB(), body.AuthMode)
	if err != nil {
		if errors.Is(err, service.ErrAuxDevicePolicyInvalid) {
			c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "更新辅助设备授权策略失败"})
		return
	}
	c.JSON(http.StatusOK, policy)
}

func AdminListAuxDevices(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	res, err := service.ListAuxDevicesWithDB(scriptDB(), service.AuxDeviceListFilter{
		Keyword: c.Query("keyword"),
		Status:  c.Query("status"),
		Page:    page,
		Size:    size,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "查询辅助设备列表失败"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, res)
}

func AdminUpsertAuxDevice(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	admin, _ := currentOperator(c)
	var input service.AuxDeviceUpsertInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	dev, err := service.UpsertAuxDeviceWithDB(scriptDB(), admin, input)
	if err != nil {
		if errors.Is(err, service.ErrAuxDeviceSNInvalid) || errors.Is(err, service.ErrAuxDeviceStatusInvalid) {
			c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "保存辅助设备失败"})
		return
	}
	c.JSON(http.StatusOK, dev)
}

func AdminUpdateAuxDevice(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "设备 ID 参数错误"})
		return
	}
	var input service.AuxDeviceUpsertInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	dev, err := service.UpdateAuxDeviceByIDWithDB(scriptDB(), id, input)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrAuxDeviceNotFound):
			c.JSON(http.StatusNotFound, gin.H{"message": err.Error()})
		case errors.Is(err, service.ErrAuxDeviceStatusInvalid):
			c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"message": "更新辅助设备失败"})
		}
		return
	}
	c.JSON(http.StatusOK, dev)
}

func AdminDeleteAuxDevice(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "设备 ID 参数错误"})
		return
	}
	if err := service.DeleteAuxDeviceWithDB(scriptDB(), id); err != nil {
		if errors.Is(err, service.ErrAuxDeviceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "删除辅助设备失败"})
		return
	}
	c.Status(http.StatusNoContent)
}

func AdminListAuxDeviceUsageLogs(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, _ := strconv.Atoi(c.DefaultQuery("size", "20"))
	uid64, _ := strconv.ParseInt(strings.TrimSpace(c.Query("userId")), 10, 32)
	sid64, _ := strconv.ParseInt(strings.TrimSpace(c.Query("scriptId")), 10, 32)
	res, err := service.ListAuxDeviceUsageLogsWithDB(scriptDB(), service.AuxDeviceUsageLogFilter{
		SN:       c.Query("sn"),
		UserID:   int32(uid64),
		ScriptID: int32(sid64),
		Page:     page,
		Size:     size,
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "查询辅助设备使用记录失败"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, res)
}

func AdminListAuxFirmwareVersions(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	items, err := service.ListAuxFirmwareVersionsWithDB(scriptDB())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "获取辅助设备固件列表失败"})
		return
	}
	var currentView any
	if cur, curErr := service.CurrentAuxFirmwareWithDB(scriptDB()); curErr == nil {
		var manifest map[string]any
		_ = json.Unmarshal([]byte(cur.ManifestJSON), &manifest)
		currentView = gin.H{
			"source":        cur.Source,
			"id":            cur.ID,
			"version":       cur.Version,
			"filename":      cur.Filename,
			"boot0Version":  cur.Boot0Version,
			"boot0Abi":      cur.Boot0ABI,
			"boot1Version":  cur.Boot1Version,
			"appVersion":    cur.AppVersion,
			"copierVersion": cur.CopierVersion,
			"fullSha256":    cur.FullSHA256,
			"manifest":      manifest,
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": items, "current": currentView})
}

func AdminUploadAuxFirmwareVersion(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	admin, _ := currentOperator(c)
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请选择 firmware/Ch552WebHid 编译产物（.zip / .bin / .hex / .json）"})
		return
	}
	if file.Size <= 0 || file.Size > service.AuxFirmwareMaxBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"message": "固件文件大小超出限制（最大 2 MiB）"})
		return
	}
	f, err := file.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "读取上传文件失败"})
		return
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, service.AuxFirmwareMaxBytes+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "读取上传文件失败"})
		return
	}
	publish := strings.EqualFold(strings.TrimSpace(c.DefaultPostForm("publish", "true")), "true")
	created, err := service.UploadAuxFirmwareVersionWithDB(
		scriptDB(), admin, c.PostForm("version"), file.Filename, c.PostForm("remark"), raw, publish,
	)
	if err != nil {
		if errors.Is(err, service.ErrAuxFirmwareInvalid) || errors.Is(err, service.ErrAuxFirmwareABIMismatch) {
			c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "解析或保存固件失败"})
		return
	}
	c.JSON(http.StatusOK, created)
}

func AdminPublishAuxFirmwareVersion(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 32)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "固件版本参数错误"})
		return
	}
	row, err := service.PublishAuxFirmwareVersionWithDB(scriptDB(), int32(id))
	if err != nil {
		if errors.Is(err, service.ErrAuxFirmwareNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "发布固件版本失败"})
		return
	}
	c.JSON(http.StatusOK, row)
}

func AdminDeleteAuxFirmwareVersion(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 32)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "固件版本参数错误"})
		return
	}
	if err := service.DeleteAuxFirmwareVersionWithDB(scriptDB(), int32(id)); err != nil {
		if errors.Is(err, service.ErrAuxFirmwareNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "删除固件版本失败"})
		return
	}
	c.Status(http.StatusNoContent)
}

// AuthorizeAuxDevice checks whether a connected CH552 chip SN is allowed under
// the site's whitelist_only / blacklist_only policy and updates device inventory.
func AuthorizeAuxDevice(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	var input service.AuxDeviceAuthorizeInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	res, err := service.AuthorizeAuxDeviceWithDB(scriptDB(), operator, input)
	if err != nil {
		if errors.Is(err, service.ErrAuxDeviceSNInvalid) {
			c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "核验辅助设备授权失败"})
		return
	}
	c.Header("Cache-Control", "no-store")
	if !res.Allowed {
		c.JSON(http.StatusForbidden, res)
		return
	}
	c.JSON(http.StatusOK, res)
}

func GetCurrentAuxFirmware(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	if sn := strings.TrimSpace(c.Query("sn")); sn != "" {
		authRes, err := service.AuthorizeAuxDeviceWithDB(scriptDB(), operator, service.AuxDeviceAuthorizeInput{SN: sn})
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
			return
		}
		if !authRes.Allowed {
			c.JSON(http.StatusForbidden, authRes)
			return
		}
	}
	cur, err := service.CurrentAuxFirmwareWithDB(scriptDB())
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": err.Error()})
		return
	}
	var manifest map[string]any
	_ = json.Unmarshal([]byte(cur.ManifestJSON), &manifest)
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{
		"source":        cur.Source,
		"id":            cur.ID,
		"version":       cur.Version,
		"boot0Version":  cur.Boot0Version,
		"boot0Abi":      cur.Boot0ABI,
		"boot1Version":  cur.Boot1Version,
		"appVersion":    cur.AppVersion,
		"copierVersion": cur.CopierVersion,
		"manifest":      manifest,
	})
}

func DownloadCurrentAuxFirmwareFile(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	admin := isAdminUser(&operator)
	name := strings.TrimSpace(c.Param("name"))
	// Non-admin WebHID flashing MUST present an authorized CH552 chip SN before
	// downloading Boot0.bin / OnlyA.bin / Boot0Copier.bin.
	if !admin {
		sn := strings.TrimSpace(c.Query("sn"))
		authRes, err := service.AuthorizeAuxDeviceWithDB(scriptDB(), operator, service.AuxDeviceAuthorizeInput{
			SN:       sn,
			ForFlash: true,
		})
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
			return
		}
		if !authRes.Allowed {
			c.JSON(http.StatusForbidden, authRes)
			return
		}
	}
	cur, err := service.CurrentAuxFirmwareWithDB(scriptDB())
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": err.Error()})
		return
	}
	data, contentType, err := cur.FileBytes(name, admin)
	if err != nil {
		if errors.Is(err, service.ErrScriptForbidden) {
			c.JSON(http.StatusForbidden, gin.H{"message": "完整镜像仅限管理员下载"})
			return
		}
		c.JSON(http.StatusNotFound, gin.H{"message": err.Error()})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, contentType, data)
}
