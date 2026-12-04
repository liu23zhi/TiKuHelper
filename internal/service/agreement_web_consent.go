package service

import (
	"context"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type WebAgreementPrincipal struct {
	UserID         int32
	BrowserDigest  string
	BrowserExpires time.Time
}

func (p WebAgreementPrincipal) subject(now time.Time) string {
	if p.UserID > 0 && p.BrowserDigest == "" {
		return "a:" + strconv.FormatInt(int64(p.UserID), 10)
	}
	if p.UserID == 0 && validAgreementDigest(p.BrowserDigest) && p.BrowserExpires.After(now) {
		return "b:" + p.BrowserDigest
	}
	return ""
}

func validAgreementDigest(hash string) bool {
	if len(hash) != 64 || hash != strings.ToLower(hash) {
		return false
	}
	_, err := hex.DecodeString(hash)
	return err == nil
}

func (s AgreementStore) WebAgreementStatus(p WebAgreementPrincipal, now time.Time) (entity.AgreementRelease, *time.Time, error) {
	r, err := s.Current()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return entity.AgreementRelease{}, nil, nil
	}
	if err != nil {
		return r, nil, err
	}
	subject := p.subject(now)
	if subject == "" {
		return r, nil, nil
	}
	var receipt entity.AgreementWebConsent
	err = s.DB.Where("release_id = ? AND subject = ? AND (expires_at IS NULL OR expires_at > ?)", r.ID, subject, now).Take(&receipt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return r, nil, nil
	}
	if err != nil {
		return r, nil, err
	}
	return r, &receipt.AcceptedAt, nil
}

func (s AgreementStore) AcceptWebAgreement(p WebAgreementPrincipal, version, hash string, now time.Time) (receipt entity.AgreementWebConsent, err error) {
	subject := p.subject(now)
	if subject == "" || !agreementVersion.MatchString(version) || !validAgreementDigest(hash) {
		return receipt, ErrAgreementInput
	}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		// Publication must not advance between checking what was read and
		// committing the matching acceptance. Use the same head lock as other
		// agreement acceptances, but never write a device or diagnostics row.
		var head entity.AgreementHead
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).First(&head, 1).Error; err != nil {
			return err
		}
		if head.ReleaseID == 0 {
			return gorm.ErrRecordNotFound
		}
		var release entity.AgreementRelease
		if err := tx.First(&release, head.ReleaseID).Error; err != nil {
			return err
		}
		if version != release.Version || hash != AgreementContentHash(release.Body) {
			return ErrAgreementConflict
		}
		receipt = entity.AgreementWebConsent{ReleaseID: release.ID, Subject: subject, ContentHash: hash, AcceptedAt: now}
		if p.UserID > 0 {
			receipt.UserID = &p.UserID
		} else {
			receipt.ExpiresAt = &p.BrowserExpires
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&receipt).Error; err != nil {
			return err
		}
		// A locking read sees the row that won a concurrent MySQL upsert
		// even when REPEATABLE READ's earlier snapshot predates its insert.
		return tx.Clauses(clause.Locking{Strength: "SHARE"}).
			Where("release_id = ? AND subject = ?", release.ID, subject).Take(&receipt).Error
	})
	return
}

// Expiry applies only to anonymous receipts; accepted accounts retain their
// release history. A cleanup failure does not make expired receipts effective.
func PurgeExpiredWebAgreementReceipts(db *gorm.DB, now time.Time) error {
	return db.Where("expires_at <= ? AND user_id IS NULL", now).Delete(&entity.AgreementWebConsent{}).Error
}

func StartWebAgreementReceiptCleanup(db *gorm.DB) func() {
	ctx, cancel := context.WithCancel(dbqueue.WithPriority(context.Background(), dbqueue.PriorityLow))
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			run, stop := context.WithTimeout(ctx, 5*time.Second)
			if err := PurgeExpiredWebAgreementReceipts(db.WithContext(run), time.Now().UTC()); err != nil && ctx.Err() == nil {
				logger.SysWarn("匿名 Web 协议回执清理失败，下次定时重试")
			}
			stop()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
