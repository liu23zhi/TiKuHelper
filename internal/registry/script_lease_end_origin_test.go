package registry

import (
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestLeaseEndOriginMigrationDoesNotGuessHistoricalOrigin(t *testing.T) {
	db := newRevokeReasonMigrationDB(t)
	if err := db.Exec(`INSERT INTO script_run_sessions (script_id,user_id,access_token_id,token_hash,identity_hash,lease_slot,activated_at,expires_at) VALUES (1,1,1,'synthetic-token-hash','synthetic-id-hash',1,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE script_exchange_tokens (
		id INTEGER PRIMARY KEY AUTOINCREMENT, script_id INTEGER NOT NULL, version_id INTEGER NOT NULL DEFAULT 0,
		purpose VARCHAR(16) NOT NULL DEFAULT 'exchange', launch_address VARCHAR(512) NOT NULL DEFAULT '',
		authorization_kind VARCHAR(8) NOT NULL DEFAULT '', authorization_generation INTEGER NOT NULL DEFAULT 0,
		token_hash CHAR(64) NOT NULL, expires_at DATETIME NOT NULL, used_at DATETIME, created_at DATETIME)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO script_exchange_tokens (script_id, purpose, token_hash, expires_at)
		VALUES (1,'activation','prior-ticket-hash',CURRENT_TIMESTAMP)`).Error; err != nil {
		t.Fatal(err)
	}
	if db.Migrator().HasColumn(&entity.ScriptRunSession{}, "EndOriginHash") || db.Migrator().HasColumn(&entity.ScriptExchangeToken{}, "EndOriginHash") {
		t.Fatal("old fixture already has a provenance column")
	}
	for range 2 {
		if err := db.AutoMigrate(&entity.ScriptExchangeToken{}, &entity.ScriptRunSession{}); err != nil {
			t.Fatal(err)
		}
	}
	var row entity.ScriptRunSession
	if err := db.First(&row, 1).Error; err != nil {
		t.Fatal(err)
	}
	if row.EndOriginHash != "" || row.LeaseSlot == nil || *row.LeaseSlot != 1 || row.TokenHash != "synthetic-token-hash" {
		t.Fatal("schema upgrade guessed authority or rewrote existing run")
	}

	var ticket entity.ScriptExchangeToken
	if err := db.First(&ticket, 1).Error; err != nil {
		t.Fatal(err)
	}
	if ticket.EndOriginHash != "" || ticket.Purpose != "activation" || ticket.UsedAt != nil || ticket.TokenHash != "prior-ticket-hash" {
		t.Fatal("schema upgrade guessed authority or rewrote historical ticket")
	}
}
