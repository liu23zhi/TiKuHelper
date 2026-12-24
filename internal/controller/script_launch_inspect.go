package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

const scriptLaunchInspectPath = "/api/script-launch/inspect"

func scriptLaunchInspectTransportAllowed(c *gin.Context) bool {
	return (c.Request.TLS != nil || c.GetBool(scriptProxyHTTPSKey) || service.IsPrivateScriptHost(c.Request.Host)) &&
		(service.SiteHostsEmpty() || service.IsConfiguredSiteAuthority(c.Request.Host))
}

// InspectScriptLaunch accepts only first-party ordinary API credentials; the
// requester-supplied address is data to resolve locally, never a network target.
func InspectScriptLaunch(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	if !scriptLaunchInspectTransportAllowed(c) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	values := c.Request.Header.Values("Authorization")
	if len(values) != 1 || len(c.Request.Header.Values("X-Script-Identity")) != 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请提供普通账号访问令牌"})
		return
	}
	scheme, token, ok := strings.Cut(strings.TrimSpace(values[0]), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsAny(token, " \t\r\n") {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请提供普通账号访问令牌"})
		return
	}
	db := scriptDB()
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法核对脚本状态"})
		return
	}
	db = db.WithContext(c.Request.Context())
	actor, err := service.ResolveAccessTokenFromBasicAuth(db, values[0])
	if err != nil || actor.AccessToken.ScriptID != 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请提供普通账号访问令牌"})
		return
	}
	address, ok := scriptInspectAddress(http.MaxBytesReader(c.Writer, c.Request.Body, 8192))
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"message": "无效的脚本地址"})
		return
	}
	result, err := service.InspectOwnedScriptAddressWithDB(db, actor.User.ID, address)
	switch {
	case errors.Is(err, service.ErrScriptInspectAddress):
		c.JSON(http.StatusBadRequest, gin.H{"message": "无效的脚本地址"})
	case errors.Is(err, service.ErrScriptNotFound):
		c.JSON(http.StatusNotFound, gin.H{"message": "脚本地址不可用"})
	case err != nil:
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法核对脚本状态"})
	default:
		c.JSON(http.StatusOK, result)
	}
}

// Enforce precisely one address field, not a last-value-wins JSON object.
func scriptInspectAddress(body io.Reader) (string, bool) {
	d := json.NewDecoder(body)
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return "", false
	}
	if field, err := d.Token(); err != nil || field != "address" {
		return "", false
	}
	var address string
	if err := d.Decode(&address); err != nil || address == "" {
		return "", false
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return "", false
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return "", false
	}
	return address, true
}
