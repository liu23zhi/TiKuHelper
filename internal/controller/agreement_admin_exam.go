package controller

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

// Check transport before Auth can refresh the administrator's session cookie.
func RequireAdminExamConsentTLS(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !agreementTLS(c, "admin_diagnostic_agreement") {
		c.Abort()
		return
	}
	c.Next()
}

// A closure-pending account can still log in for account recovery, but must
// not see or modify another account's consent.
func RequireEnabledAdminExamConsent(c *gin.Context) {
	actor, ok := currentOperator(c)
	if !ok {
		c.Abort()
		return
	}
	if !strings.EqualFold(strings.TrimSpace(actor.Status), "enabled") {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "admin_required"})
		return
	}
	c.Next()
}

var AdminExamConsents = agreementAdmin("list_diagnostic_consents", logActionSearch, func(c *gin.Context, s service.AgreementStore) (any, error) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || c.Request.ContentLength != 0 || c.Request.URL.ForceQuery {
		return nil, service.ErrAgreementInput
	}
	for key, values := range query {
		if (key != "limit" && key != "offset" && key != "userId") || len(values) != 1 || values[0] == "" {
			return nil, service.ErrAgreementInput
		}
	}
	limit, offset, err := agreementPage(c)
	if err != nil {
		return nil, err
	}
	var userID *int32
	if query.Has("userId") {
		raw := query.Get("userId")
		id, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != raw {
			return nil, service.ErrAgreementInput
		}
		target := int32(id)
		userID = &target
	}
	return s.AdminExamConsents(userID, limit, offset)
})

func WithdrawAdminExamConsent(c *gin.Context) {
	const op = "admin_diagnostic_withdraw"
	if !requireAdmin(c) {
		return
	}
	actor, ok := currentOperator(c)
	if !ok {
		return
	}
	ref, epoch, err := readOwnerExamWithdrawal(c)
	if err != nil || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		agreementFail(c, op, service.ErrAgreementInput)
		return
	}
	s, ok := agreementStore(c, op)
	if !ok {
		return
	}
	// The service writes the withdrawal and the separate admin audit atomically.
	if err = s.WithdrawAdminExamConsent(actor.ID, ref, epoch); err != nil {
		if errors.Is(err, service.ErrAgreementAdminRequired) {
			c.JSON(http.StatusForbidden, gin.H{"operation": op, "code": "admin_required"})
			return
		}
		agreementFail(c, op, err)
		return
	}
	c.Status(http.StatusNoContent)
}
