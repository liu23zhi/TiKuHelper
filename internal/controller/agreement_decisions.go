package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

// AgreementDecisionStatus is a separate, authenticated view of the decision
// epoch. Older clients keep their exact /status response schema.
func AgreementDecisionStatus(c *gin.Context) {
	const op = "decision_status"
	s, ok := agreementStore(c, op)
	if !ok || !ordinaryAgreementTransport(c, op) {
		return
	}
	if c.Request.URL.RawQuery != "" {
		agreementFail(c, op, service.ErrAgreementInput)
		return
	}
	st, err := s.DecisionStatus(agreementProof(c))
	if err != nil {
		agreementFail(c, op, err)
		return
	}
	c.JSON(http.StatusOK, st)
}

func SubmitAgreementDecision(c *gin.Context) {
	const op = "submit_decision"
	s, ok := agreementStore(c, op)
	if !ok || !ordinaryAgreementTransport(c, op) {
		return
	}
	in, err := readAgreementDecision(c)
	if c.Request.URL.RawQuery != "" || err != nil {
		agreementFail(c, op, service.ErrAgreementInput)
		return
	}
	out, err := s.ApplyDecision(agreementProof(c), in)
	if err != nil {
		agreementFail(c, op, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// Decision fields identify exactly what the user confirmed. Reject duplicate
// or differently cased fields instead of accepting the JSON decoder's defaults.
func readAgreementDecision(c *gin.Context) (service.AgreementDecisionInput, error) {
	var in service.AgreementDecisionInput
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 4096))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return in, service.ErrAgreementInput
	}
	fields := map[string]any{
		"version": &in.Version, "content_hash": &in.ContentHash,
		"epoch": &in.Epoch, "request_id": &in.RequestID, "action": &in.Action,
	}
	for d.More() {
		token, err := d.Token()
		name, valid := token.(string)
		value, present := fields[name]
		if err != nil || !valid || !present || d.Decode(value) != nil {
			return in, service.ErrAgreementInput
		}
		delete(fields, name)
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || len(fields) != 0 || in.Epoch == nil {
		return in, service.ErrAgreementInput
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return in, service.ErrAgreementInput
	}
	return in, nil
}
