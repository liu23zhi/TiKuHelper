package tikuindex

import (
	"context"
	"gorm.io/gorm"
	"strings"
	"testing"
)

// Tests only: a designated loopback instance, never a caller-supplied URL.
func StartLocalFixture(t *testing.T, db *gorm.DB, secret string) {
	t.Helper()
	stop := start(context.Background(), db, "http://127.0.0.1:19246", secret)
	i := lookup(db)
	t.Cleanup(func() {
		stop()
		if i.alias == "" {
			return
		}
		var old map[string]any
		_ = i.request(context.Background(), "GET", "_alias/"+i.alias, nil, &old)
		for name := range old {
			if strings.HasPrefix(name, i.alias+"-") {
				_ = i.request(context.Background(), "DELETE", name, nil, nil)
			}
		}
		i.client.CloseIdleConnections()
	})
}
