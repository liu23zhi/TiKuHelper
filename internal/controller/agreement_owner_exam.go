package controller

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

const ownerExamConsentPath = "/api/user/diagnostic-agreements"

func isOwnerExamConsentRoute(path string) bool {
	return path == ownerExamConsentPath || path == ownerExamConsentPath+"/withdraw"
}

// Refuse plaintext before the login middleware can refresh a session cookie.
func RequireOwnerExamConsentTLS(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !agreementTLS(c, "owner_diagnostic_agreement") {
		c.Abort()
		return
	}
	c.Next()
}

func OwnerExamConsents(c *gin.Context) {
	const op = "owner_diagnostic_consents"
	owner, ok := currentOperator(c)
	if !ok {
		return
	}
	if c.Request.ContentLength != 0 || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		agreementFail(c, op, service.ErrAgreementInput)
		return
	}
	s, ok := agreementStore(c, op)
	if !ok {
		return
	}
	out, err := s.OwnerExamConsents(owner.ID)
	if err != nil {
		agreementFail(c, op, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

func WithdrawOwnerExamConsent(c *gin.Context) {
	const op = "owner_diagnostic_withdraw"
	owner, ok := currentOperator(c)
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
	if err = s.WithdrawOwnerExamConsent(owner.ID, ref, epoch); err != nil {
		agreementFail(c, op, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func readOwnerExamWithdrawal(c *gin.Context) (string, *int64, error) {
	invalid := service.ErrAgreementInput
	typ, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || typ != "application/json" {
		return "", nil, invalid
	}
	var ref string
	var epoch *int64
	fields := map[string]any{"consentRef": &ref, "epoch": &epoch}
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 512))
	if begin, err := d.Token(); err != nil || begin != json.Delim('{') {
		return "", nil, invalid
	}
	for d.More() {
		raw, err := d.Token()
		name, ok := raw.(string)
		field, found := fields[name]
		if err != nil || !ok || !found || d.Decode(field) != nil {
			return "", nil, invalid
		}
		delete(fields, name)
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || len(fields) != 0 || epoch == nil {
		return "", nil, invalid
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return "", nil, invalid
	}
	return ref, epoch, nil
}
