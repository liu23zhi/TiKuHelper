package controller

import (
	"time"

	"github.com/itihey/tikuAdapter/internal/service"
)

// scriptHeartbeatControlEnvelope is the existing fixed wire shape, not an
// extensible command payload. Its constructor accepts only the expiry.
type scriptHeartbeatControlEnvelope struct {
	Destroy       bool      `json:"destroy"`
	DestroyReason string    `json:"destroyReason"`
	ExpiresAt     time.Time `json:"expiresAt"`
	Message       string    `json:"message"`
}

func newScriptHeartbeatControlEnvelope(expiresAt time.Time) scriptHeartbeatControlEnvelope {
	return scriptHeartbeatControlEnvelope{
		Destroy:       true,
		DestroyReason: service.ScriptRemoteDestructReasonLiteral,
		ExpiresAt:     expiresAt,
		Message:       service.ScriptRemoteDestructMessage,
	}
}
