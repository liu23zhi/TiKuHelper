package service

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

func TestAgreementEnrollmentOnlyRetriesUnissuedPrimaryID(t *testing.T) {
	for _, tc := range []struct {
		name        string
		idConflicts int
		hash        bool
		firstError  error
		inserts     int
		ok          bool
	}{
		{name: "new primary ID once", idConflicts: 1, inserts: 2, ok: true},
		{name: "second primary collision stops", idConflicts: 2, inserts: 2},
		{name: "proof hash conflict stops", hash: true, inserts: 1},
		{name: "other write error stops", firstError: errors.New("local fixture storage unavailable"), inserts: 1},
		{name: "mysql primary", firstError: &mysql.MySQLError{Number: 1062, Message: "Duplicate entry 'synthetic' for key 'PRIMARY'"}, inserts: 2, ok: true},
		{name: "mysql qualified primary", firstError: &mysql.MySQLError{Number: 1062, Message: "Duplicate entry 'synthetic' for key 'agreement_devices.PRIMARY'"}, inserts: 2, ok: true},
		{name: "mysql secondary uniqueness stops", firstError: &mysql.MySQLError{Number: 1062, Message: "Duplicate entry 'synthetic' for key 'idx_agreement_devices_secret_hash'"}, inserts: 1},
		{name: "unspecified duplicate stops", firstError: gorm.ErrDuplicatedKey, inserts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "agreements.db")), &gorm.Config{
				Logger: gormlog.Default.LogMode(gormlog.Silent),
			})
			if err != nil {
				t.Fatal(err)
			}
			sqlDB, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sqlDB.Close() })
			if err := db.AutoMigrate(&entity.AgreementDevice{}); err != nil {
				t.Fatal(err)
			}
			owner := int32(42)
			existing := entity.AgreementDevice{
				ID: "12345678-1234-4234-8234-123456789abc", UserID: &owner,
				SecretHash: agreementDigest("synthetic-existing-installation"), ClientKind: ClientKindExamClient,
			}
			if err := db.Create(&existing).Error; err != nil {
				t.Fatal(err)
			}
			var candidates []entity.AgreementDevice
			// Observe freshly generated candidates; SQLite constraint failures
			// are real, and the MySQL errors exercise recognition only.
			if err := db.Callback().Create().Before("gorm:create").Register("test:agreement-enrollment", func(tx *gorm.DB) {
				row, ok := tx.Statement.Dest.(*entity.AgreementDevice)
				if !ok {
					return
				}
				candidates = append(candidates, *row)
				switch {
				case len(candidates) == 1 && tc.firstError != nil:
					_ = tx.AddError(tc.firstError)
				case len(candidates) <= tc.idConflicts:
					row.ID = existing.ID
				case tc.hash:
					row.SecretHash = existing.SecretHash
				}
			}); err != nil {
				t.Fatal(err)
			}

			got, proof, enrollErr := (AgreementStore{DB: db}).Enroll()
			if len(candidates) != tc.inserts {
				t.Fatalf("insert attempts = %d, want %d (error: %v)", len(candidates), tc.inserts, enrollErr)
			}
			for _, candidate := range candidates {
				id, err := uuid.Parse(candidate.ID)
				if err != nil || id.Version() != 4 || id.Variant() != uuid.RFC4122 ||
					candidate.UserID != nil || candidate.ClientKind != ClientKindUnknown {
					t.Fatal("expected an independently allocated, unbound UUIDv4 candidate")
				}
			}
			if len(candidates) == 2 &&
				(candidates[0].ID == candidates[1].ID || candidates[0].SecretHash == candidates[1].SecretHash) {
				t.Fatal("retry reused a failed candidate or proof hash")
			}
			want := int64(1)
			if tc.ok {
				want++
				last := candidates[len(candidates)-1]
				if enrollErr != nil || !reflect.DeepEqual(got, last) ||
					len(proof) != 47 || !strings.HasPrefix(proof, "agd_") || agreementDigest(proof) != got.SecretHash {
					t.Fatalf("only the fresh persisted candidate can issue an unbound proof: %v", enrollErr)
				}
			} else if enrollErr == nil || proof != "" || got != (entity.AgreementDevice{}) {
				t.Fatalf("failure must not return an installation or proof: %v", enrollErr)
			}
			if !tc.ok && tc.firstError != nil && !errors.Is(enrollErr, tc.firstError) {
				t.Fatalf("write error was replaced or retried: %v", enrollErr)
			}
			var old entity.AgreementDevice
			if err := db.Where("id = ?", existing.ID).First(&old).Error; err != nil || !reflect.DeepEqual(old, existing) {
				t.Fatalf("enrollment mutated the existing installation: %v", err)
			}
			var count int64
			if err := db.Model(&entity.AgreementDevice{}).Count(&count).Error; err != nil || count != want {
				t.Fatalf("stored installations = %d, want %d (error: %v)", count, want, err)
			}
		})
	}
}
