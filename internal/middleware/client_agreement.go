package middleware

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

// The mode selects an agreement and grants no privilege. Generic API clients
// without a browser association retain their existing credential contract.
func ClientAgreement(c *gin.Context, db *gorm.DB, userID int32, device string) bool {
	const checked = "checked_client_agreement"
	if c.GetBool(checked) {
		return true
	}
	modes := c.Request.Header.Values("X-Client-Mode")
	if len(c.Request.Header.Values(DeviceIDHeader)) > 1 {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "agreement_required"})
		return false
	}
	if len(modes) == 0 {
		scope, err := service.RecordedClientScope(db, userID, device)
		if errors.Is(err, service.ErrAgreementConflict) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "agreement_required"})
			return false
		}
		if err != nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": "agreement_unavailable"})
			return false
		}
		if scope == "" {
			c.Set(checked, true)
			return true
		}
		modes = []string{scope}
	}
	if len(modes) != 1 || (modes[0] != service.ClientKindExtension && modes[0] != service.AgreementNativeBrowser) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "agreement_required"})
		return false
	}
	allowed, err := service.ClientAgreementCurrent(db, modes[0], userID, device)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": "agreement_unavailable"})
		return false
	}
	if !allowed {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "agreement_required", "clientKind": modes[0]})
		return false
	}
	c.Set(checked, true)
	return true
}
