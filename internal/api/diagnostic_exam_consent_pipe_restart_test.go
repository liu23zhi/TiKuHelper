package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

type ownedExamFixtureLease struct {
	grant    service.ScriptRunSessionGrant
	identity string
	row      entity.ScriptRunSession
}

func openOwnedExamNextFixtureLease(t *testing.T, db *gorm.DB, owner entity.User, script service.ScriptListItem,
	issuedOrigin, firstToken, firstIdentity, peer string, firstRowID int64,
) ownedExamFixtureLease {
	t.Helper()
	pin, err := url.Parse(issuedOrigin)
	if err != nil || pin.Scheme != "https" || pin.Host == "" {
		t.Fatal("first synthetic lease did not retain its own issued loopback-fixture launcher origin")
	}
	// The first child has already exited and the owner has withdrawn its
	// diagnostic consent. Return its still-live synthetic slot via its own
	// authenticated end operation before preparing the next fixture run.
	if err := service.EndScriptRunSessionWithDB(db, script.ShortCode, "Bearer "+firstToken, firstIdentity, peer, pin.Host); err != nil {
		t.Fatalf("could not return the first approved synthetic runtime slot: %v", err)
	}
	var first entity.ScriptRunSession
	if err := db.First(&first, firstRowID).Error; err != nil || first.RevokedAt == nil ||
		first.RevokedReason != entity.ScriptRevokeReasonClientEnded || first.LeaseSlot != nil {
		t.Fatal("fixture could not prove the original synthetic runtime slot was actually released")
	}
	next, err := service.IssueScriptExchangeTokenWithDB(db, owner, script.ID, 0)
	if err != nil {
		t.Fatal("could not issue next synthetic run for the same owned reusable script")
	}
	ticket, err := service.ExchangeScriptTokenWithDB(db, next.ShortCode, next.Token)
	if err != nil {
		t.Fatal("could not prepare the next sanctioned synthetic run")
	}
	result := ownedExamFixtureLease{identity: strings.Repeat("82", 32)}
	result.grant, err = service.ActivateLeasedScriptRunSessionWithDB(db, script.ShortCode, ticket.ActivationToken, result.identity, peer, 5)
	if err != nil {
		t.Fatalf("second synthetic run did not acquire the returned slot: %v", err)
	}
	if err := db.Where("script_id = ? AND lease_slot = ?", script.ID, script.ID).Take(&result.row).Error; err != nil ||
		result.row.ID == firstRowID || result.row.RevokedAt != nil {
		t.Fatal("second process did not get a new live row")
	}
	return result
}

func runOwnedExamPipeColdChild(t *testing.T, ctx context.Context, exe string, port int, origin string,
	roots *x509.CertPool, next ownedExamFixtureLease, beforeAccept, ownerWithdraw func(),
) (nativeExamPipeBatch, int) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--consent-pipe-cold")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		_ = in.Close()
		if !waited {
			cancel()
			_ = cmd.Wait()
		}
	}()
	if _, err := fmt.Fprintf(in, "%d %s %s %s\n", port, next.grant.Token, next.identity, next.grant.ExpiresAt.UTC().Format(time.RFC3339)); err != nil {
		t.Fatal("could not pass the second approved synthetic grant over its private pipe")
	}
	lines := bufio.NewScanner(out)
	relay := newNativeExamPipeRelay(t, ctx, origin, roots, lines, in, next.grant.Token, next.identity)
	batch := relay.run(secondOwnedExamWireIDs, beforeAccept, ownerWithdraw)
	_ = in.Close()
	if lines.Scan() || lines.Err() != nil {
		t.Fatal("second owned x86 process emitted an extra frame")
	}
	err = cmd.Wait()
	waited = true
	if err != nil || stderr.Len() != 0 {
		t.Fatalf("second owned native run failed (%v, diagnostic bytes=%d)", err, stderr.Len())
	}
	return batch, cmd.Process.Pid
}
