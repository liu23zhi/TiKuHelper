package controller

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/model"
)

// The capability is specific to the authenticated installation or script, not
// just the server version. Re-check on writes even after a successful probe.
func imageAgreementCurrent(c *gin.Context, userID, scriptID int32) bool {
	if userID <= 0 || (scriptID == 0 && c.GetHeader(middleware.DeviceIDHeader) == "") {
		return false
	}
	db := resolveSearchPersistenceDB()
	return db != nil && service.ImageAgreementCurrent(db.WithContext(c.Request.Context()), c.GetHeader("X-Client-Mode"), userID, c.GetHeader(middleware.DeviceIDHeader), scriptID)
}

func admitQuestionImages(c *gin.Context, e *model.QuestionEvidence, userID, scriptID int32) bool {
	if !e.UsesInlineImages() {
		return true
	}
	if !imageAgreementCurrent(c, userID, scriptID) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "agreement_required", "message": "请先签收当前客户端的图片搜题协议"})
		return false
	}
	e.Version = 2
	e.PrepareImages()
	return true
}

// Keep the transport body solely for dispatch/idempotency. Authentication
// errors and audit snapshots must never include even a prefix of the bytes.
func imageSafeSearchBody(raw string) string {
	var req model.SearchRequest
	if json.Unmarshal([]byte(raw), &req) != nil {
		return "[invalid request]"
	}
	if !req.QuestionEvidence.UsesInlineImages() {
		return raw
	}
	req.QuestionEvidence = req.QuestionEvidence.WithoutImageData()
	clean, _ := json.Marshal(req)
	return string(clean)
}

func imageCollectionResponse(resp model.SearchResponse, req model.SearchRequest) model.SearchResponse {
	resp.Question = req.ImageLookupQuestion(resp.Question)
	return resp
}
