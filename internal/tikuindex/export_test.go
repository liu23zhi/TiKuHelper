package tikuindex

import (
	"context"
	"gorm.io/gorm"
	"os"
	"strings"
	"testing"
)

// Tests only: a designated loopback instance, never a caller-supplied URL.
func StartLocalFixture(t *testing.T, db *gorm.DB, secret string) func() {
	t.Helper()
	endpoint := "http://127.0.0.1:19246"
	if os.Getenv("TIKU_BUNDLED") == "1" && os.Getenv("TIKU_TEST_ES_PASSWORD_FILE") == "/run/tiku-gateway/elastic.password" {
		endpoint = "http://127.0.0.1:9200"
	}
	stop := start(context.Background(), db, endpoint, secret)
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
	return stop
}
