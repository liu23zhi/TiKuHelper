package controller

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

// ReadScriptLongAddress is an ordinary authenticated Web API resource. Its
// identity is a canonical positive int32, independent of the incoming Host.
func ReadScriptLongAddress(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	u := c.Request.URL
	id, linkID, valid := service.ParseScriptLongAddressPath(u.Path)
	if !valid || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery {
		c.Status(http.StatusNotFound)
		return
	}
	db := scriptDB()
	if db == nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	view, err := service.ReadScriptLongAddressWithDB(db.WithContext(c.Request.Context()), operator, id, linkID)
	switch {
	case errors.Is(err, service.ErrScriptNotFound):
		c.Status(http.StatusNotFound)
	case err != nil:
		c.Status(http.StatusServiceUnavailable)
	case c.Request.Method == http.MethodHead:
		c.Header("Content-Type", "application/json; charset=utf-8")
		c.Status(http.StatusOK)
	default:
		c.JSON(http.StatusOK, view)
	}
}
