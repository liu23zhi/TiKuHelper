package service

import "testing"

// Only compiled into the service test binary. Keep code generation,
// persistence, verification and the audit trail on their production paths.
func UseTestSMSDelivery(t *testing.T, send func(phone, content string) error) {
	t.Helper()
	previous := smsSender
	smsSender = func(SystemSettingDetail) SMSProvider { return stubSMSProvider(send) }
	t.Cleanup(func() { smsSender = previous })
}
