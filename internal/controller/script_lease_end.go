package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

func EndScriptRunSession(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	secure := c.Request.TLS != nil || c.GetBool(scriptProxyHTTPSKey)
	if !secure && !service.IsPrivateScriptHost(c.Request.Host) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	if c.Request.ContentLength != 0 || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if len(c.Request.Header.Values("Authorization")) != 1 || len(c.Request.Header.Values("X-Script-Identity")) != 1 {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	db := scriptDB()
	if db == nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	requestScheme := "https"
	if !secure {
		requestScheme = "http"
	}
	err := service.EndScriptRunSessionWithDB(db.WithContext(c.Request.Context()), c.Param("shortCode"), c.GetHeader("Authorization"),
		c.GetHeader("X-Script-Identity"), c.ClientIP(), c.Request.Host, requestScheme)
	if err != nil {
		writeScriptError(c, err, "无法结束当前运行会话")
		return
	}
	c.Status(http.StatusNoContent)
}
