package controller

import (
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

// An explicit page or pageSize opts in. With neither parameter the response
// keeps the existing array contract for older callers.
func parseConsoleListPage(c *gin.Context) (page, pageSize int, paginated bool, err error) {
	values := c.Request.URL.Query()
	paginated = values.Has("page") || values.Has("pageSize")
	page, pageSize = 1, service.ConsoleListDefaultPageSize
	if values.Has("page") {
		if page, err = strconv.Atoi(strings.TrimSpace(values.Get("page"))); err != nil {
			return 0, 0, paginated, service.ErrConsoleListPage
		}
	}
	if values.Has("pageSize") {
		if pageSize, err = strconv.Atoi(strings.TrimSpace(values.Get("pageSize"))); err != nil {
			return 0, 0, paginated, service.ErrConsoleListPage
		}
		pageSize = min(pageSize, service.ConsoleListMaxPageSize)
	}
	_, err = service.ConsoleListOffset(page, pageSize)
	return
}
