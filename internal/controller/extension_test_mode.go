package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

var errTestExtensionRequest = errors.New("invalid test extension request")

func testExtensionFailure(c *gin.Context, err error) {
	status, code, message := http.StatusServiceUnavailable, "extension_test_storage", "测试扩展存储暂不可用"
	var max *http.MaxBytesError
	switch {
	case errors.Is(err, errTestExtensionRequest):
		status, code, message = http.StatusBadRequest, "invalid_request", "请求格式不正确"
	case errors.Is(err, service.ErrInvalidTestExtension):
		status, code, message = http.StatusBadRequest, "invalid_extension_test_package", "请上传有效的浏览器扩展 ZIP 或 CRX"
	case errors.As(err, &max), errors.Is(err, service.ErrTestExtensionTooLarge):
		status, code, message = http.StatusRequestEntityTooLarge, "extension_test_too_large", "测试包不能超过 32 MiB"
	case errors.Is(err, service.ErrExtensionUnavailable):
		status, code, message = http.StatusNotFound, "extension_test_unavailable", "暂无可用的测试扩展"
	case errors.Is(err, service.ErrExtensionChanged):
		status, code, message = http.StatusConflict, "extension_test_changed", "测试包已变更，请刷新后重试"
	}
	c.JSON(status, gin.H{"code": code, "message": message})
}

func validTestDigest(value string) bool {
	return len(value) == 64 && strings.Trim(value, "0123456789abcdef") == ""
}

func readTestSwitch(r *http.Request) (enabled bool, digest string, ok bool) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1025))
	if err != nil || len(raw) > 1024 {
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return
	}
	var value *bool
	for decoder.More() {
		name, err := decoder.Token()
		if err != nil {
			return
		}
		switch name {
		case "enabled":
			if value != nil || decoder.Decode(&value) != nil || value == nil {
				return
			}
		case "sha256":
			if digest != "" || decoder.Decode(&digest) != nil || !validTestDigest(digest) {
				return
			}
		default:
			return
		}
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') || value == nil || digest == "" {
		return
	}
	if _, err := decoder.Token(); err != io.EOF {
		return
	}
	return *value, digest, true
}

// Stream just one file. The upload never gets a path or a name on disk.
func readTestUpload(r *http.Request) ([]byte, string, error) {
	if r.ContentLength > service.MaxExtensionTestBytes+(64<<10) {
		return nil, "", service.ErrTestExtensionTooLarge
	}
	multipart, err := r.MultipartReader()
	if err != nil {
		return nil, "", errTestExtensionRequest
	}
	file, err := multipart.NextRawPart()
	if err != nil || file.FormName() != "file" || len(file.Header.Values("Content-Disposition")) != 1 ||
		len(file.Header.Values("Content-Transfer-Encoding")) != 0 {
		return nil, "", errTestExtensionRequest
	}
	format := strings.TrimPrefix(strings.ToLower(path.Ext(file.FileName())), ".")
	if format != "zip" && format != "crx" {
		return nil, "", service.ErrInvalidTestExtension
	}
	data, err := io.ReadAll(io.LimitReader(file, service.MaxExtensionTestBytes+1))
	if len(data) > service.MaxExtensionTestBytes {
		return nil, "", service.ErrTestExtensionTooLarge
	}
	if err != nil {
		var max *http.MaxBytesError
		if errors.As(err, &max) {
			return nil, "", err
		}
		return nil, "", errTestExtensionRequest
	}
	if _, err = multipart.NextRawPart(); err != io.EOF {
		return nil, "", errTestExtensionRequest
	}
	return data, format, nil
}

func AdminExtensionTest(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	store, err := extensionSettingsStore()
	if err != nil || store == nil {
		testExtensionFailure(c, service.ErrTestExtensionStorage)
		return
	}
	var state service.ExtensionTestState
	switch c.Request.Method {
	case http.MethodGet:
		state, err = store.TestExtensionState()
	case http.MethodPost:
		data, format, readErr := readTestUpload(c.Request)
		if readErr != nil {
			testExtensionFailure(c, readErr)
			return
		}
		state, err = store.UploadTestExtension(data, format)
	case http.MethodPut:
		enabled, digest, ok := readTestSwitch(c.Request)
		if !ok {
			testExtensionFailure(c, errTestExtensionRequest)
			return
		}
		state, err = store.SetTestExtensionEnabled(enabled, digest)
	case http.MethodDelete:
		state, err = store.DeleteTestExtension()
	default:
		c.Status(http.StatusMethodNotAllowed)
		return
	}
	if err != nil {
		testExtensionFailure(c, err)
		return
	}
	c.JSON(http.StatusOK, state)
}

func testExtensionPrivateOnly(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "extension_test_private_only", "message": "请使用获准的内网或本机地址"})
}

func testExtensionSource(c *gin.Context) (*service.ExtensionStore, bool) {
	c.Header("Cache-Control", "no-store")
	h := c.Request.Header
	if !extensionTestSourceAllowed(c) || len(h.Values("Origin")) != 0 || len(h.Values("Authorization")) != 0 ||
		len(h.Values("Cookie")) != 0 || len(h.Values("X-Script-Identity")) != 0 || len(h.Values("X-Agreement-Device")) != 0 {
		testExtensionPrivateOnly(c)
		return nil, false
	}
	store, err := extensionSettingsStore()
	if err != nil || store == nil {
		testExtensionFailure(c, service.ErrTestExtensionStorage)
		return nil, false
	}
	return store, true
}

func ExtensionTestLatest(c *gin.Context) {
	store, ok := testExtensionSource(c)
	if !ok {
		return
	}
	if c.Request.URL.RawQuery != "" {
		testExtensionFailure(c, errTestExtensionRequest)
		return
	}
	state, err := store.TestExtensionState()
	if err != nil || !state.Enabled || state.Release == nil {
		testExtensionFailure(c, service.ErrExtensionUnavailable)
		return
	}
	c.JSON(http.StatusOK, state.Release)
}

func ExtensionTestDownload(c *gin.Context) {
	store, ok := testExtensionSource(c)
	if !ok {
		return
	}
	digest, hasPrefix := strings.CutPrefix(c.Request.URL.RawQuery, "sha256=")
	if !hasPrefix || !validTestDigest(digest) {
		testExtensionFailure(c, errTestExtensionRequest)
		return
	}
	release, data, err := store.DownloadTestExtension(digest)
	if err != nil {
		testExtensionFailure(c, err)
		return
	}
	c.Header("X-Extension-Id", release.ExtensionID)
	c.Header("X-Extension-Version", release.Version)
	c.Data(http.StatusOK, "application/x-chrome-extension", data)
}
