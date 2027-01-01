package controller

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/dao"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/service"
)

var createCaptchaChallengeWithDB = func(scene string, requestIP string) (service.CaptchaChallengeResult, error) {
	return service.CreateCaptchaChallengeWithDB(dao.User.UnderlyingDB(), scene, requestIP)
}

var verifyCaptchaChallengeWithDB = func(challengeID string, scene string, captchaCode string, requestIP string) (service.CaptchaTokenResult, error) {
	return service.VerifyCaptchaChallengeWithDB(dao.User.UnderlyingDB(), challengeID, scene, captchaCode, requestIP)
}

var verifyRemoteCaptchaWithDB = func(input service.RemoteCaptchaVerifyInput) (service.CaptchaTokenResult, error) {
	return service.VerifyRemoteCaptchaWithDB(dao.User.UnderlyingDB(), input)
}

var fetchRemoteCaptchaWithDB = func(input service.RemoteCaptchaProxyInput) ([]byte, string, error) {
	return service.FetchRemoteCaptchaWithDB(input)
}

var checkRemoteCaptchaWithDB = func(input service.RemoteCaptchaProxyInput) ([]byte, string, error) {
	return service.CheckRemoteCaptchaWithDB(input)
}

var loadCaptchaSettings = func() (service.SystemSettingDetail, error) {
	return service.GetSystemSettingDetailWithDB(withDatabasePriority(dao.User.UnderlyingDB(), context.Background(), dbqueue.PriorityLow))
}

func respondCaptchaUnavailable(c *gin.Context, err error) bool {
	if !errors.Is(err, service.ErrCaptchaStorageUnavailable) {
		return false
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{"message": service.ErrCaptchaStorageUnavailable.Error()})
	return true
}

func respondCaptchaFailure(c *gin.Context, err error) {
	if !respondCaptchaUnavailable(c, err) {
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
	}
}

func requireCaptchaProvider(c *gin.Context, expected string) (service.SystemSettingDetail, bool) {
	settings, err := loadCaptchaSettings()
	if err != nil {
		c.JSON(400, gin.H{"message": "验证码配置读取失败"})
		return service.SystemSettingDetail{}, false
	}
	active := strings.ToLower(strings.TrimSpace(settings.CaptchaProvider))
	if active == "" {
		active = service.DefaultCaptchaProvider
	}
	if active != expected {
		if expected == service.CaptchaProviderLocal {
			c.JSON(400, gin.H{"message": "当前未启用本地图形验证码"})
		} else {
			c.JSON(400, gin.H{"message": "当前未启用远程人机验证"})
		}
		return service.SystemSettingDetail{}, false
	}
	return settings, true
}

func CreateCaptchaChallenge(c *gin.Context) {
	var payload struct {
		Scene string `json:"scene"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(400, gin.H{"message": "参数错误"})
		return
	}
	if _, ok := requireCaptchaProvider(c, service.CaptchaProviderLocal); !ok {
		return
	}
	result, err := createCaptchaChallengeWithDB(strings.TrimSpace(payload.Scene), strings.TrimSpace(c.ClientIP()))
	if err != nil {
		respondCaptchaFailure(c, err)
		return
	}
	c.JSON(200, result)
}

func VerifyRemoteCaptcha(c *gin.Context) {
	var payload struct {
		Scene     string `json:"scene"`
		CaptchaID string `json:"captchaId"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(400, gin.H{"message": "参数错误"})
		return
	}
	settings, ok := requireCaptchaProvider(c, service.CaptchaProviderRemote)
	if !ok {
		return
	}
	result, err := verifyRemoteCaptchaWithDB(service.RemoteCaptchaVerifyInput{
		Scene:      strings.TrimSpace(payload.Scene),
		CaptchaID:  strings.TrimSpace(payload.CaptchaID),
		RequestIP:  strings.TrimSpace(c.ClientIP()),
		APIBaseURL: settings.CaptchaAPIBaseURL,
		APIKey:     settings.CaptchaAPIKey,
	})
	if err != nil {
		respondCaptchaFailure(c, err)
		return
	}
	c.JSON(200, result)
}

func ProxyRemoteCaptchaGenerate(c *gin.Context) {
	settings, ok := requireCaptchaProvider(c, service.CaptchaProviderRemote)
	if !ok {
		return
	}
	payload, contentType, err := fetchRemoteCaptchaWithDB(service.RemoteCaptchaProxyInput{
		DB:          dao.User.UnderlyingDB(),
		APIBaseURL:  settings.CaptchaAPIBaseURL,
		APIKey:      settings.CaptchaAPIKey,
		CaptchaType: strings.TrimSpace(c.Query("type")),
		RequestIP:   strings.TrimSpace(c.ClientIP()),
	})
	if err != nil {
		respondCaptchaFailure(c, err)
		return
	}
	c.Data(200, contentType, payload)
}

func ProxyRemoteCaptchaCheck(c *gin.Context) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(400, gin.H{"message": "参数错误"})
		return
	}
	settings, ok := requireCaptchaProvider(c, service.CaptchaProviderRemote)
	if !ok {
		return
	}
	payload, contentType, err := checkRemoteCaptchaWithDB(service.RemoteCaptchaProxyInput{
		DB:         dao.User.UnderlyingDB(),
		APIBaseURL: settings.CaptchaAPIBaseURL,
		APIKey:     settings.CaptchaAPIKey,
		Body:       body,
		RequestIP:  strings.TrimSpace(c.ClientIP()),
	})
	if err != nil {
		respondCaptchaFailure(c, err)
		return
	}
	c.Data(200, contentType, payload)
}

func VerifyCaptchaChallenge(c *gin.Context) {
	var payload struct {
		ChallengeID string `json:"challengeId"`
		Scene       string `json:"scene"`
		CaptchaCode string `json:"captchaCode"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(400, gin.H{"message": "参数错误"})
		return
	}
	if _, ok := requireCaptchaProvider(c, service.CaptchaProviderLocal); !ok {
		return
	}
	result, err := verifyCaptchaChallengeWithDB(strings.TrimSpace(payload.ChallengeID), strings.TrimSpace(payload.Scene), strings.TrimSpace(payload.CaptchaCode), strings.TrimSpace(c.ClientIP()))
	if err != nil {
		respondCaptchaFailure(c, err)
		return
	}
	c.JSON(200, result)
}
