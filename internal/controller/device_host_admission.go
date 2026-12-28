package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
)

// DeviceHostAdmission explicitly registers an ordinary native host before its
// first browser. It never invokes script-session auth or any search/billing path.
func DeviceHostAdmission(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if strings.TrimSpace(c.GetHeader("X-Script-Identity")) != "" || strings.TrimSpace(c.GetHeader("X-Script-Token")) != "" {
		c.JSON(http.StatusForbidden, gin.H{"message": "考试脚本凭据不能登记普通设备"})
		return
	}
	authorization := strings.TrimSpace(c.GetHeader("Authorization"))
	if authorization == "" {
		writeDeviceHostError(c, service.ErrInvalidAccessTokenAuthorization)
		return
	}
	db := deviceSessionDB(c)
	if db == nil {
		writeDeviceHostError(c, service.ErrDeviceHostUnavailable)
		return
	}
	auth, err := service.ResolveDeviceHostAccessToken(db, authorization)
	if err != nil {
		writeDeviceHostError(c, err)
		return
	}
	var input struct {
		DeviceID       string `json:"deviceId"`
		ClientInstance string `json:"clientInstance"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || decoder.Decode(new(any)) != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请求体格式错误"})
		return
	}
	// A mode selects the required agreement. Only a confirmed host registration
	// without a browser Origin or extension proof marks a new native binding.
	h := c.Request.Header
	var mode, agreementScope string
	if singleHeader(h, "X-Client-Mode", service.NativeBrowserMode) && len(h.Values("Origin")) == 0 && len(h.Values(agreementDeviceHeader)) == 0 {
		mode = service.NativeBrowserMode
	}
	modes := h.Values("X-Client-Mode")
	if len(modes) == 0 && len(h.Values(agreementDeviceHeader)) > 0 {
		// Older extensions carried a proof but no explicit mode.
		modes = []string{service.ClientKindExtension}
	}
	if len(modes) > 0 {
		if len(modes) != 1 || len(h.Values(agreementDeviceHeader)) > 1 || (modes[0] != service.ClientKindExtension && modes[0] != service.AgreementNativeBrowser) {
			agreementFail(c, "admission", service.ErrAgreementInput)
			return
		}
		agreementScope = modes[0]
		allowed, err := service.ConfirmDeviceAgreement(db, agreementScope, auth.User.ID, input.DeviceID, agreementProof(c))
		if err != nil && !service.AgreementScopeError(err) {
			agreementFail(c, "admission", err)
			return
		}
		if !allowed {
			c.JSON(http.StatusForbidden, gin.H{"code": "agreement_required", "clientKind": modes[0]})
			return
		}
	} else if !middleware.ClientAgreement(c, db, auth.User.ID, input.DeviceID) {
		return
	}
	deviceID, decision, err := service.AdmitClientDeviceHost(db, auth, input.DeviceID, input.ClientInstance, c.ClientIP(), mode, agreementScope, agreementProof(c).Secret)
	if err != nil {
		writeDeviceHostError(c, err)
		return
	}
	if !decision.Allowed {
		if decision.Reason == service.DevicePoolReasonDeviceIDConflict {
			WriteDeviceConflict(c)
			return
		}
		c.JSON(http.StatusForbidden, service.DeviceLimitDecisionBody(decision))
		return
	}
	// Switch reporting is separate from the required business agreement.
	// Link it only after admission and when the current policy allows it.
	if (c.GetBool(privateClientHTTPKey) || c.Request.TLS != nil || c.GetBool(scriptProxyHTTPSKey) && len(h.Values("X-Forwarded-Proto")) == 1) &&
		len(h.Values(agreementDeviceHeader)) == 1 && len(h.Values("Authorization")) == 1 &&
		len(h.Values("X-Script-Identity")) == 0 && len(h.Values("X-Script-Token")) == 0 {
		_ = (service.AgreementStore{DB: db}).LinkExtensionSwitch(agreementProof(c), deviceID, input.ClientInstance, extensionSwitchPolicy)
	}
	c.JSON(http.StatusOK, gin.H{"admitted": true, "deviceId": deviceID})
}

func writeDeviceHostError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidAccessTokenAuthorization):
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请提供有效普通访问令牌"})
	case errors.Is(err, service.ErrDeviceHostAccountBanned):
		c.JSON(http.StatusForbidden, gin.H{"code": "ACCOUNT_BANNED", "message": service.ErrDeviceHostAccountBanned.Error()})
	case errors.Is(err, service.ErrDeviceHostInvalidIdentity):
		c.JSON(http.StatusBadRequest, gin.H{"message": service.ErrDeviceHostInvalidIdentity.Error()})
	default:
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": service.ErrDeviceHostUnavailable.Error()})
	}
}
