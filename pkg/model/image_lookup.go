package model

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

// ImageLookupQuestion projects stable identity into the existing local DB
// hash input without changing the visible response, provider prompt or bill.
// Preserve URL-only identities on older clients. Never match a collapsed
// formula by its remaining text alone.
func (req SearchRequest) ImageLookupQuestion(question string) string {
	e := req.QuestionEvidence
	if e == nil || e.Version < 2 || (len(e.StemImages)+len(e.OptionImages) == 0 && e.QuestionScreenshot == nil) {
		return question
	}
	body, _ := json.Marshal(e.WithoutImageData())
	return fmt.Sprintf("%s [图:%x]", question, sha256.Sum256(body))
}
