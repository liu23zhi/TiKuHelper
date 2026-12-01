package controller

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

// 图片检测请求域名（url 模式）的管理员配置 + 上游取图中转。
//
// # 为什么要有这个设置
//
// 上游 UAPI 图片检测的网关按**总请求体**卡 10,485,760 字节（实测），
// 而它文档标称 20 MB —— 也就是说 file 直传路径上「10 MiB 以上的图永远送不出去」，
// 且返回的是 nginx 的 HTML 413，不是文档写的 JSON FILE_TOO_LARGE。
//
// 它的 `url` 模式由上游自己去抓图，请求体只有一个地址串，不受该闸门限制
// （实测 20 MiB / 100 MB / 200 MB 均可正常返回判定）。
//
// 但工单图片是**加密私有存储**，上游抓不到。所以 url 模式需要一个「这道工序
// 期间才存在」的公网地址：先把字节挂到临时中转，生成不可猜的 token，把地址交给
// 上游，抓完即失效（见 service/sensitive_image_relay.go）。
//
// 管理员配置的就是这个中转地址的**前缀**，例如 http://guangzhou.zelly.cn:10086。
// 留空 = 不启用该通道，保持 file 直传 + 10 MiB 上限（最保守的默认）。
//
// # 三个必须说清的边界
//
//  1. **默认空**：不配置就完全没有公网暴露面，中转路由直接 404。
//  2. **只影响送检通道**，不改变工单图片本身的存储、加密、权限与展示规则。
//  3. **url 模式下不再限制文件大小**，上限交给上游（实测到 200 MB 仍可用）。

// SensitiveImageRequestBaseURLStatus 读取当前配置（管理员）。
//
// 同时回一个 `urlMode` 布尔，让前端不必自己判断「空串 = file 模式」这条隐含规则。
func SensitiveImageRequestBaseURLStatus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db := sensitiveImageAdminDB(c)
	if db == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "数据库未初始化"})
		return
	}
	baseURL := service.GetSensitiveImageRequestBaseURLWithDB(db)
	c.JSON(http.StatusOK, gin.H{
		"requestBaseUrl": baseURL,
		"urlMode":        baseURL != "",
		"directMaxBytes": service.SensitiveImageDirectMaxBytes,
	})
}

// SensitiveImageRequestBaseURLUpdate 保存配置（管理员）。
//
// 空串合法，等于关闭 url 模式。非法值返回 400 并给出可执行的提示，
// 不做「静默截断/自动补协议」—— 配置与实际请求地址不一致时排查成本极高。
func SensitiveImageRequestBaseURLUpdate(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	var request struct {
		RequestBaseURL *string `json:"requestBaseUrl"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数无效"})
		return
	}
	if request.RequestBaseURL == nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "缺少 requestBaseUrl 字段"})
		return
	}
	db := sensitiveImageAdminDB(c)
	if db == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "数据库未初始化"})
		return
	}
	saved, err := service.SetSensitiveImageRequestBaseURLWithDB(db, *request.RequestBaseURL)
	if err != nil {
		if errors.Is(err, service.ErrSensitiveImageBaseURLInvalid) {
			c.JSON(http.StatusBadRequest, gin.H{
				"message": "请填写 http(s) 协议 + 域名 + 可选端口，例如 http://guangzhou.zelly.cn:10086（不能带路径、账号或查询参数）",
			})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "保存图片检测请求域名失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"requestBaseUrl": saved,
		"urlMode":        saved != "",
		"directMaxBytes": service.SensitiveImageDirectMaxBytes,
	})
}

// PublicSensitiveImageRelay 上游取图中转（**公开，无鉴权**）。
//
// 这是本仓唯一一条会把图片字节发给未鉴权调用方的路由，因此约束写在最前面：
//
//  1. **未配置公网域名时直接 404**：等于该路由不存在，不留任何暴露面。
//  2. token 由 crypto/rand 生成，TTL 3 分钟、最多 5 次读取，抓完立即作废。
//  3. 只回 Content-Type 与字节正文；不回附件 ID、工单 ID、SHA256、诊断编号。
//  4. 响应带 no-store，避免被中间层缓存后在 TTL 之后仍可读取。
//
// 宁可 404 而不 403：403 会告诉扫描者「这个 token 格式对但过期了」，
// 404 对所有失败原因给同一个回答。
func PublicSensitiveImageRelay(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	db := sensitiveImageAdminDB(c)
	// 未配置域名 = 未启用该通道。这里不区分「token 错」与「通道没开」。
	if db == nil || !service.SensitiveImageUsesURLModeWithDB(db) {
		c.Status(http.StatusNotFound)
		return
	}
	data, contentType, err := service.TakeSensitiveImageRelay(c.Param("token"))
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	c.Data(http.StatusOK, contentType, data)
}
