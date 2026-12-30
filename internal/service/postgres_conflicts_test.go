package service

import (
	"fmt"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// Called by TestPostgresServiceConflicts in the isolated bootstrap process.
func CheckPostgresServiceConflicts(t *testing.T, db *gorm.DB) {
	orderID := int32(312)
	address := "fixture"
	for _, tc := range []struct {
		table, index  string
		first, second any
	}{
		{"access_token_quota_epochs", "uk_access_token_quota_epochs_token_epoch",
			&entity.AccessTokenQuotaEpoch{TokenID: 1, Epoch: 1}, &entity.AccessTokenQuotaEpoch{TokenID: 1, Epoch: 1}},
		{"ticket_refunds", "idx_ticket_refunds_order_id",
			&entity.TicketRefund{OrderID: &orderID, RefundNo: "a"}, &entity.TicketRefund{OrderID: &orderID, RefundNo: "b"}},
		{"ticket_refund_order_lines", "idx_ticket_refund_order_lines_order_id",
			&entity.TicketRefundOrderLine{OrderID: orderID, RefundNo: "a"}, &entity.TicketRefundOrderLine{OrderID: orderID, RefundNo: "b"}},
		{"user_scripts", "ux_user_scripts_short_entry",
			&entity.UserScript{ShortCode: "a", ShortEntryAddressKey: &address}, &entity.UserScript{ShortCode: "b", ShortEntryAddressKey: &address}},
	} {
		t.Run(tc.table, func(t *testing.T) {
			err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Create(tc.first).Error; err != nil {
					return err
				}
				return tx.Create(tc.second).Error
			})
			if !postgresUniqueConflict(err, tc.table, tc.index) || postgresUniqueConflict(err, tc.table, "unrelated") ||
				isUniqueConstraintViolation(err) != (tc.table == entity.TableNameAccessTokenQuotaEpoch) {
				t.Fatalf("unexpected constraint classification: %v", err)
			}
			var count int64
			if err := db.Table(tc.table).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("expected rollback, count=%d, err=%v", count, err)
			}
		})
	}
	t.Run("payment-event", func(t *testing.T) {
		if err := db.Transaction(func(tx *gorm.DB) error {
			order := entity.RechargeOrder{ID: 42, OrderNo: "pg-fixture", UserID: 1, Amount: 1}
			for _, want := range []bool{true, false} {
				first, err := claimRechargePaymentEventInTx(tx, order, "fixture", "success", paymentEventSourceNotify)
				if err != nil || first != want {
					return fmt.Errorf("first credit = %v, want %v, err=%v", first, want, err)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("agreement-device", func(t *testing.T) {
		old := entity.AgreementDevice{ID: "12345678-1234-4234-8234-123456789abc", SecretHash: "fixture"}
		if err := db.Create(&old).Error; err != nil {
			t.Fatal(err)
		}
		const hook = "test:pg-enrollment"
		attempts := 0
		if err := db.Callback().Create().Before("gorm:create").Register(hook, func(tx *gorm.DB) {
			if row, ok := tx.Statement.Dest.(*entity.AgreementDevice); ok {
				attempts++
				if attempts == 1 {
					row.ID = old.ID
				} else if attempts > 2 {
					row.SecretHash = old.SecretHash
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
		defer db.Callback().Create().Remove(hook)
		if err := db.Transaction(func(tx *gorm.DB) error {
			got, _, err := (AgreementStore{DB: tx}).Enroll()
			if err != nil || got.ID == old.ID || attempts != 2 {
				return fmt.Errorf("expected one ID retry in the same transaction, attempts=%d, err=%v", attempts, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, proof, err := (AgreementStore{DB: db}).Enroll(); err == nil || proof != "" || attempts != 3 {
			t.Fatal("unexpected retry for secondary constraint")
		}
	})
}
