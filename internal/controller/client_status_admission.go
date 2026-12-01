package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
)

// AdmitClientStatusDevice establishes the D04 relation in the same transaction
// as ordinary device admission. Never fall back to legacy registration here.
func AdmitClientStatusDevice(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if _, _, ok := middleware.DiagnosticStatusTransportQuery(c.Request); !ok {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_mode"})
		return
	}
	store, cred, ok := d04StatusCredentials(c, "diagnostic_status_admission")
	if !ok {
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	deviceID, instance, ok := decodeStatusAdmissionJSON(dec)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_status_admission"})
		return
	}
	admitted, decision, err := service.AdmitD04DeviceHost(store.DB, cred, deviceID, instance)
	if err != nil {
		if errors.Is(err, service.ErrDeviceHostInvalidIdentity) {
			c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_status_admission"})
			return
		}
		d04StatusError(c, err)
		return
	}
	if !decision.Allowed {
		if decision.Reason == service.DevicePoolReasonDeviceIDConflict {
			WriteDeviceConflict(c)
			return
		}
		c.JSON(http.StatusForbidden, gin.H{"code": "DEVICE_LIMIT_EXCEEDED", "reason": decision.Reason,
			"message": decision.Message, "limit": decision.Limit, "used": decision.Used})
		return
	}
	c.JSON(http.StatusOK, gin.H{"admitted": true, "deviceId": admitted})
}

func decodeStatusAdmissionJSON(dec *json.Decoder) (deviceID, instance string, ok bool) {
	open, err := dec.Token()
	if err != nil || open != json.Delim('{') {
		return "", "", false
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return "", "", false
		}
		switch key {
		case "deviceId":
			if deviceID != "" || dec.Decode(&deviceID) != nil || deviceID == "" {
				return "", "", false
			}
		case "clientInstance":
			if instance != "" || dec.Decode(&instance) != nil || instance == "" {
				return "", "", false
			}
		default:
			return "", "", false
		}
	}
	close, err := dec.Token()
	if err != nil || close != json.Delim('}') || deviceID == "" || instance == "" {
		return "", "", false
	}
	_, err = dec.Token()
	return deviceID, instance, errors.Is(err, io.EOF)
}
