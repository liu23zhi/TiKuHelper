package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

const ownedReadinessEvent = `{"event_id":"33333333-3333-4333-8333-333333333333","event_seq":1,"time":"2026-01-01T00:00:00.000Z","event":"sync.success","level":"info"}`
const ownedReadinessBody = `{"mode":"native_exam","version":"1.2.3","device_id":"exam-owned-device","launch_id":"11111111-1111-4111-8111-111111111111","batch_id":"22222222-2222-4222-8222-222222222222","entries":[` + ownedReadinessEvent + `]}`

func TestOwnedReadinessPacketExact(t *testing.T) {
	gin.SetMode(gin.TestMode)
	replace := func(old, new string) string { return strings.Replace(ownedReadinessBody, old, new, 1) }
	for _, tt := range []struct{ name, body string }{
		{"exact", ownedReadinessBody},
		{"other_mode", replace(`"native_exam"`, `"extension"`)},
		{"other_event", replace(`"sync.success"`, `"runtime.error"`)},
		{"other_level", replace(`"info"`, `"warn"`)},
		{"noninitial_sequence", replace(`"event_seq":1`, `"event_seq":2`)},
		{"no_entries", replace(ownedReadinessEvent, "")},
		{"two_entries", replace(ownedReadinessEvent, ownedReadinessEvent+","+ownedReadinessEvent)},
		{"browser_even_empty", replace(`"version":`, `"browser_id":"","version":`)},
		{"duration_even_null", replace(`"time":`, `"duration_ms":null,"time":`)},
		{"count_even_zero", replace(`"time":`, `"count":0,"time":`)},
		{"unknown_envelope", replace(`"version":`, `"unexpected":"","version":`)},
		{"unknown_event", replace(`"time":`, `"unexpected":"","time":`)},
		{"duplicate_envelope", replace(`"version":`, `"mode":"native_exam","version":`)},
		{"duplicate_event", replace(`"time":`, `"level":"info","time":`)},
		{"case_changed_envelope", replace(`"device_id":`, `"Device_ID":`)},
		{"case_changed_event", replace(`"level":`, `"LEVEL":`)},
		{"missing_envelope_field", replace(`"version":"1.2.3",`, "")},
		{"missing_event_field", replace(`"time":"2026-01-01T00:00:00.000Z",`, "")},
		{"null_entries", replace("["+ownedReadinessEvent+"]", `null`)},
		{"null_entry", replace(ownedReadinessEvent, `null`)},
		{"null_launch", replace(`"11111111-1111-4111-8111-111111111111"`, `null`)},
		{"null_time", replace(`"2026-01-01T00:00:00.000Z"`, `null`)},
		{"trailing_json", ownedReadinessBody + `{}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/extension-logs/batches", strings.NewReader(tt.body))
			var packet ownedDiagnosticReadinessPacket
			ok := readLogJSON(c, &packet, 64<<10)
			if tt.name != "exact" {
				if ok || w.Code != http.StatusBadRequest {
					t.Fatalf("allowed noncontract packet: ok=%v status=%d", ok, w.Code)
				}
				return
			}
			if !ok || packet.DeviceID != "exam-owned-device" || len(packet.Entries) != 1 || packet.Entries[0].Event != "sync.success" {
				t.Fatalf("exact packet was not preserved: ok=%v status=%d", ok, w.Code)
			}
		})
	}
}
