package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/service"
)

func GetScriptInteractionDefaults(c *gin.Context) {
	if _, ok := currentOperator(c); !ok {
		return
	}
	db := withDatabasePriority(resolveSearchPersistenceDB(), databaseRequestContext(c), dbqueue.PriorityLow)
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法读取脚本交互默认值"})
		return
	}
	defaults, err := service.GetScriptInteractionDefaults(db)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法读取脚本交互默认值"})
		return
	}
	c.JSON(http.StatusOK, defaults)
}

func UpdateScriptInteractionDefaults(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"message": "脚本交互默认值请求体过大"})
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"message": "无法读取脚本交互默认值"})
		}
		return
	}
	db := withDatabasePriority(resolveSearchPersistenceDB(), databaseRequestContext(c), dbqueue.PriorityLow)
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法保存脚本交互默认值"})
		return
	}
	defaults, err := service.SaveScriptInteractionDefaults(db, raw)
	switch {
	case errors.Is(err, service.ErrInvalidScriptInteractionDefaults):
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
	case err != nil:
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法保存脚本交互默认值"})
	default:
		c.JSON(http.StatusOK, defaults)
	}
}
