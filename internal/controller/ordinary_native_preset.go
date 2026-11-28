package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/service"
)

func PreviewOrdinaryNativePreset(c *gin.Context) {
	if _, ok := currentOperator(c); !ok {
		return
	}
	db := withDatabasePriority(resolveSearchPersistenceDB(), databaseRequestContext(c), dbqueue.PriorityLow)
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法读取普通原生预置"})
		return
	}
	preset, err := service.GetOrdinaryNativePreset(db)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法读取普通原生预置"})
		return
	}
	c.JSON(http.StatusOK, preset)
}

func UpdateOrdinaryNativePreset(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"message": "预置内容过大"})
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"message": "无法读取预置内容"})
		}
		return
	}
	db := withDatabasePriority(resolveSearchPersistenceDB(), databaseRequestContext(c), dbqueue.PriorityLow)
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法保存普通原生预置"})
		return
	}
	preset, err := service.SaveOrdinaryNativePreset(db, raw)
	switch {
	case errors.Is(err, service.ErrInvalidOrdinaryNativePreset):
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
	case err != nil:
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法保存普通原生预置"})
	default:
		c.JSON(http.StatusOK, preset)
	}
}
