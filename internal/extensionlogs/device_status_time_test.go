package extensionlogs

import "testing"

func TestSummarizeDeviceStatusUsesReceiveInstant(t *testing.T) {
	for _, tc := range []struct {
		name string
		old  string
		last string
	}{
		{"fraction after exact second", "2026-11-30T12:30:06Z", "2026-11-30T12:30:06.123Z"},
		{"numeric offset before later UTC instant", "2026-11-30T20:30:06.123456789+08:00", "2026-11-30T12:30:06.124Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := DiagnosticReceiptRow{Session: Session{DeviceID: devA, Mode: ModeExtension}, ReceivedAt: tc.old}
			last := DiagnosticReceiptRow{Session: Session{DeviceID: devA, Mode: ModeExam}, ReceivedAt: tc.last}
			for _, entries := range [][]DiagnosticReceiptRow{{old, last}, {last, old}} {
				rows := SummarizeDeviceStatus(entries)
				if len(rows) != 1 || rows[0].ReceiptCount != 2 || rows[0].Mode != "" || rows[0].LastReceivedAt != tc.last {
					t.Errorf("summarized %+v, want two cross-mode events with latest %q", rows, tc.last)
				}
			}
		})
	}
}

func TestSummarizeDeviceStatusDoesNotReportInvalidReceiveEvidence(t *testing.T) {
	v1 := "2026-11-30T12:30:06.123456789Z"
	rows := SummarizeDeviceStatus([]DiagnosticReceiptRow{
		{Session: Session{DeviceID: devA, Mode: ModeExtension}, ReceivedAt: v1},
		{Session: Session{DeviceID: devA, Mode: ModeExam}, ReceivedAt: "not-a-time"},
		{Session: Session{DeviceID: devB, Mode: ModeExam}, ReceivedAt: ""},
	})
	if len(rows) != 1 || rows[0].DeviceID != devA || rows[0].Mode != ModeExtension ||
		rows[0].ReceiptCount != 1 || rows[0].LastReceivedAt != v1 || rows[0].State != DiagnosticStateReceived {
		t.Fatalf("summarized %+v, want only one event with valid server receive time %q", rows, v1)
	}
}
