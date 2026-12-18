package controller

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/service"
	pkgerrors "github.com/itihey/tikuAdapter/pkg/errors"
	"github.com/itihey/tikuAdapter/pkg/model"
)

func SearchAccountConfigList(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	configs, err := service.ListSearchAccountConfigsWithDB(withDatabasePriority(manager.GetManager().GetDB(), context.Background(), dbqueue.PriorityLow))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"message": "获取默认账号配置失败",
		})
		return
	}

	c.JSON(http.StatusOK, configs)
}

func channelConfigError(c *gin.Context, err error) {
	if errors.Is(err, service.ErrUnsupportedSearchAccountProvider) || errors.Is(err, service.ErrInvalidSearchAccountFlatPrice) || errors.Is(err, service.ErrSearchChannelInput) {
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"message": "保存或读取题库渠道失败"})
}

func CreateSearchAccountConfig(c *gin.Context) { saveSearchAccountConfig(c, true) }
func UpdateSearchAccountConfig(c *gin.Context) { saveSearchAccountConfig(c, false) }

func saveSearchAccountConfig(c *gin.Context, create bool) {
	if !requireAdmin(c) {
		return
	}
	var input service.UpdateSearchAccountConfigInput
	if c.ShouldBindJSON(&input) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请检查渠道参数，调用上限只能为非负整数。"})
		return
	}
	db := manager.GetManager().GetDB()
	var config service.SearchAccountConfigView
	var err error
	if create {
		config, err = service.CreateSearchAccountConfigWithDB(db, input)
	} else {
		config, err = service.UpdateSearchAccountConfigWithDB(db, c.Param("provider"), input)
	}
	if err != nil {
		channelConfigError(c, err)
		return
	}
	invalidateSearchResultCaches("题库渠道配置已更新")
	c.JSON(http.StatusOK, config)
}

func DeleteSearchAccountConfig(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	if err := service.DeleteSearchAccountConfigWithDB(manager.GetManager().GetDB(), c.Param("provider")); err != nil {
		channelConfigError(c, err)
		return
	}
	invalidateSearchResultCaches("自定义题库已删除")
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// Probe only a stored custom endpoint and return the answer projection. Never
// pass the upstream envelope through to the UI or enqueue collection/billing.
func ProbeSearchAccountConfig(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	var req model.SearchRequest
	if c.ShouldBindJSON(&req) != nil || strings.TrimSpace(req.Question) == "" || len([]rune(req.Question)) > 12000 || len(req.Options) > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请提供有效测试题目"})
		return
	}
	req.RequestContext = c.Request.Context()
	configs, err := service.ListSearchAccountConfigsWithDB(manager.GetManager().GetDB())
	if err != nil {
		channelConfigError(c, err)
		return
	}
	for _, config := range configs {
		if config.Provider != c.Param("provider") || config.Template == nil {
			continue
		}
		answers, err := config.Template.Search(req, config.ConfirmedOrigin)
		if err != nil && !errors.Is(err, pkgerrors.ErrTargetNoAnswer) {
			c.JSON(http.StatusBadGateway, gin.H{"message": "测试请求失败，请检查地址、内网授权及响应格式。"})
			return
		}
		usable, _ := search.UsableChannelAnswers(req, answers)
		c.JSON(http.StatusOK, gin.H{"answers": usable})
		return
	}
	channelConfigError(c, service.ErrUnsupportedSearchAccountProvider)
}
