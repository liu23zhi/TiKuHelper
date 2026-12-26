package controller

import (
	"errors"
	"hash/maphash"
	"mime"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
	"golang.org/x/time/rate"
)

const (
	WebAgreementBrowserPath = "/api/agreements/web-consent"
	WebAgreementAccountPath = "/api/user/agreement"
	webAgreementCookie      = "tiku_web_agreement_browser"
)

// Independent budgets: accepting in the Web SPA cannot exhaust device
// enrollment, and both scopes keep a bounded number of per-IP buckets.
func newWebAgreementBrowserBudget() *agreementEnrollmentBudget {
	b := &agreementEnrollmentBudget{seed: maphash.MakeSeed(), global: rate.NewLimiter(rate.Every(2*time.Second), 60)}
	for i := range b.buckets {
		b.buckets[i] = rate.NewLimiter(rate.Every(10*time.Second), 12)
	}
	return b
}

var webAgreementBrowserBudget = newWebAgreementBrowserBudget()

func WebBrowserAgreement(c *gin.Context) {
	handleWebAgreement(c, 0)
}

func WebAccountAgreement(c *gin.Context) {
	if c.FullPath() == AdminWebAgreementPath && (c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"code": "invalid_scope"})
		return
	}
	user, ok := currentOperator(c)
	if !ok {
		return
	}
	handleWebAgreement(c, user.ID)
}

func handleWebAgreement(c *gin.Context, userID int32) {
	const op = "web_agreement"
	c.Header("Cache-Control", "no-store")
	if !cookieRequestContextAllowed(c) {
		c.JSON(http.StatusForbidden, gin.H{"operation": op, "code": "same_origin_required"})
		return
	}

	db := agreementDB()
	if db == nil {
		agreementFail(c, op, errors.New("no db"))
		return
	}
	store := service.AgreementStore{DB: db.WithContext(c.Request.Context())}
	if scopes, exists := c.Request.URL.Query()["scope"]; exists {
		if userID <= 0 || c.Request.Method != http.MethodGet || len(scopes) != 1 || scopes[0] != service.ClientKindExamClient {
			agreementFail(c, op, service.ErrAgreementInput)
			return
		}
		store.Scope = service.ClientKindExamClient
		release, err := store.Current()
		if err != nil {
			agreementFail(c, op, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"userId": userID, "accepted": false, "agreement": gin.H{"version": release.Version,
			"summary": release.Summary, "body": release.Body, "publishedAt": release.PublishedAt, "content_hash": service.AgreementContentHash(release.Body)}})
		return
	}
	now := time.Now().UTC()
	principal := service.WebAgreementPrincipal{UserID: userID}
	if userID == 0 {
		if cookie, err := c.Cookie(webAgreementCookie); err == nil {
			principal.BrowserDigest, principal.BrowserExpires = util.WebAgreementBrowserProof(cookie, now)
		}
	}

	if c.Request.Method == http.MethodGet {
		release, receipt, err := store.WebAgreementStatus(principal, now)
		if err != nil {
			agreementFail(c, op, err)
			return
		}
		out := gin.H{"agreement": nil, "accepted": receipt != nil}
		if release.ID != 0 {
			out["agreement"] = gin.H{"version": release.Version, "summary": release.Summary, "body": release.Body,
				"publishedAt": release.PublishedAt, "content_hash": service.AgreementContentHash(release.Body)}
		}
		if userID > 0 {
			out["userId"] = userID
		}
		if receipt != nil {
			out["acceptedAt"] = receipt.AcceptedAt
			if userID > 0 && receipt.AcceptedIP != nil {
				out["acceptedIp"] = *receipt.AcceptedIP
			}
		}
		c.JSON(http.StatusOK, out)
		return
	}

	if mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type")); err != nil || mediaType != "application/json" {
		agreementFail(c, op, service.ErrAgreementInput)
		return
	}
	type document struct {
		Version string `json:"version"`
		Hash    string `json:"content_hash"`
	}
	var in document
	if userID == 0 {
		if err := agreementJSON(c, &in); err != nil {
			agreementFail(c, op, err)
			return
		}
	} else {
		var accountInput struct {
			document
			UserID int32 `json:"userId"`
		}
		if err := agreementJSON(c, &accountInput); err != nil {
			agreementFail(c, op, err)
			return
		}
		// Confirm the chooser is still in the account that viewed this dialog.
		// The receipt owner always comes from Auth, never from the submitted ID.
		if accountInput.UserID != userID {
			agreementFail(c, op, service.ErrAgreementConflict)
			return
		}
		in = accountInput.document
	}

	freshCookie, sourceIP := "", ""
	if userID > 0 {
		sourceIP = agreementSource(c)
	} else {
		source := agreementSource(c)
		if source == "" {
			c.JSON(http.StatusServiceUnavailable, gin.H{"operation": op, "code": "source_unavailable"})
			return
		}
		if !webAgreementBrowserBudget.allow(source) {
			c.Header("Retry-After", "10")
			c.JSON(http.StatusTooManyRequests, gin.H{"operation": op, "code": "rate_limited"})
			return
		}
		if principal.BrowserDigest == "" {
			var err error
			freshCookie, err = util.NewWebAgreementBrowserCookie(now)
			if err != nil {
				agreementFail(c, op, err)
				return
			}
			principal.BrowserDigest, principal.BrowserExpires = util.WebAgreementBrowserProof(freshCookie, now)
		}
	}
	receipt, err := store.AcceptWebAgreement(principal, in.Version, in.Hash, now, sourceIP)
	if err != nil {
		agreementFail(c, op, err)
		return
	}
	if freshCookie != "" {
		http.SetCookie(c.Writer, &http.Cookie{Name: webAgreementCookie, Value: freshCookie, Path: WebAgreementBrowserPath,
			HttpOnly: true, Secure: requestIsHTTPS(c), SameSite: http.SameSiteStrictMode,
			MaxAge: int(util.WebAgreementBrowserTTL / time.Second), Expires: principal.BrowserExpires})
	}
	out := gin.H{"accepted": true, "version": in.Version, "content_hash": receipt.ContentHash, "acceptedAt": receipt.AcceptedAt}
	if userID > 0 {
		out["userId"] = userID
		if receipt.AcceptedIP != nil {
			out["acceptedIp"] = *receipt.AcceptedIP
		}
	}
	c.JSON(http.StatusOK, out)
}
