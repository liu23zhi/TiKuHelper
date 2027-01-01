package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

func TestSearchTriggerDSNDisablesUnrelatedSessionParameters(t *testing.T) {
	cfg, err := searchTriggerDSN("setup:fixture@tcp(127.0.0.1:3306)/tiku?tls=preferred&allowFallbackToPlaintext=true&allowAllFiles=true&allowCleartextPasswords=true&multiStatements=true&sql_log_bin=0")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TLS == nil || cfg.AllowFallbackToPlaintext || cfg.AllowAllFiles || cfg.AllowCleartextPasswords || cfg.MultiStatements || len(cfg.Params) != 0 {
		t.Fatal("maintenance DSN allowed unrelated session parameters or a plaintext fallback")
	}
}

func TestSearchTriggerRepairRejectsUnrelatedTargetBeforeConnecting(t *testing.T) {
	for _, adminDSN := range []string{
		"setup:private-fixture@tcp(127.0.0.1:3306)/other_db",
		"setup:private-fixture@tcp(127.0.0.2:3306)/tiku",
	} {
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = write.WriteString(adminDSN + "\n"); err != nil {
			t.Fatal(err)
		}
		write.Close()
		var output bytes.Buffer
		err = runSearchTriggerRepair(context.Background(), "app:private-fixture@tcp(127.0.0.1:3306)/tiku", read, &output, &output)
		read.Close()
		if err == nil || !strings.Contains(err.Error(), "同的地址和库名") || strings.Contains(err.Error()+output.String(), "private-fixture") {
			t.Fatal("maintenance must reject a different target without exposing credentials")
		}
	}
}
