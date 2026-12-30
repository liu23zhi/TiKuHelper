package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	sqlite "github.com/glebarez/go-sqlite"
	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlog "gorm.io/gorm/logger"
)

var (
	ErrAgreementProof            = errors.New("agreement device or owner proof required")
	ErrAgreementConflict         = errors.New("agreement revision or version changed")
	ErrAgreementInput            = errors.New("invalid agreement input")
	ErrAgreementVersionPublished = fmt.Errorf("%w: version number is already published", ErrAgreementConflict)
	ErrAgreementReservedContent  = fmt.Errorf("%w: reserved version must match the approved content", ErrAgreementInput)
	agreementVersion             = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)
)

type AgreementStore struct {
	DB    *gorm.DB
	Scope string
}
type AgreementCredentials struct{ Secret, Authorization, Identity, IP, BusinessDevice string }
type AgreementStatus struct {
	Version         string     `json:"version"`
	DeviceID        string     `json:"deviceId"`
	NeedsAcceptance bool       `json:"needsAcceptance"`
	ContentHash     string     `json:"content_hash"`
	AcceptedAt      *time.Time `json:"-"` // Only negotiated clients receive this field.
}

// AgreementContentHash hashes the exact UTF-8 body of a published release.
func AgreementContentHash(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func (s AgreementStore) SaveDraft(id, rev int64, content entity.AgreementContent) (d entity.AgreementDraft, err error) {
	if AgreementHeadID(s.Scope) == 0 || !agreementVersion.MatchString(content.Version) || strings.TrimSpace(content.Summary) == "" || len(content.Summary) > 8192 || strings.TrimSpace(content.Body) == "" || len(content.Body) > 256<<10 {
		return d, ErrAgreementInput
	}
	if id == 0 {
		if rev != 0 {
			return d, ErrAgreementInput
		}
		d = entity.AgreementDraft{AgreementContent: content, Revision: 1, Scope: s.Scope}
		err = s.DB.Create(&d).Error
		return
	}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("client_scope = ?", s.Scope).First(&d, id).Error; e != nil {
			return e
		}
		if d.Revision != rev {
			return ErrAgreementConflict
		}
		var published int64
		if e := tx.Model(&entity.AgreementRelease{}).Where("draft_id = ?", id).Count(&published).Error; e != nil {
			return e
		}
		if published != 0 {
			return ErrAgreementConflict
		}
		d.Revision++
		d.AgreementContent = content
		return tx.Save(&d).Error
	})
	return
}
func (s AgreementStore) DeleteDraft(id int64) error {
	if AgreementHeadID(s.Scope) == 0 {
		return ErrAgreementInput
	}
	r := s.DB.Where("client_scope = ?", s.Scope).Delete(&entity.AgreementDraft{}, id)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// CopyReleaseToDraft copies the server's immutable snapshot into a new, independent
// draft. The administrator can edit its content and assign an unused version.
func (s AgreementStore) CopyReleaseToDraft(id int64) (entity.AgreementDraft, error) {
	var r entity.AgreementRelease
	if err := s.DB.Where("client_scope = ?", s.Scope).First(&r, id).Error; err != nil {
		return entity.AgreementDraft{}, err
	}
	return s.SaveDraft(0, 0, entity.AgreementContent{Version: r.Version, Summary: r.Summary, Body: r.Body})
}

func (s AgreementStore) Publish(id, rev int64) (r entity.AgreementRelease, err error) {
	if id <= 0 || rev <= 0 || AgreementHeadID(s.Scope) == 0 {
		return r, ErrAgreementInput
	}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		h, e := publicationHead(tx, s.Scope, "UPDATE")
		if e != nil {
			return e
		}
		// The immutable release is the idempotency receipt even after draft deletion.
		var prior []entity.AgreementRelease
		if e := tx.Where("draft_id = ? AND client_scope = ?", id, s.Scope).Limit(1).Find(&prior).Error; e != nil {
			return e
		}
		if len(prior) > 0 {
			r = prior[0]
			if r.Revision != rev {
				return ErrAgreementConflict
			}
			return nil
		}
		var d entity.AgreementDraft
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("client_scope = ?", s.Scope).First(&d, id).Error; e != nil {
			return e
		}
		if rev != d.Revision {
			return ErrAgreementConflict
		}
		var used int64
		if e := tx.Model(&entity.AgreementRelease{}).Where("client_scope = ? AND version = ?", s.Scope, d.Version).Count(&used).Error; e != nil {
			return e
		}
		if used != 0 {
			return ErrAgreementVersionPublished
		}
		if s.Scope != "" && d.Version == ApprovedDiagnosticAgreementVersion {
			if d.AgreementContent != AgreementTemplate(s.Scope) {
				return ErrAgreementReservedContent
			}
		} else if isReservedDiagnosticAgreementVersion(d.Version) {
			if d.Summary != approvedDiagnosticAgreementSummary ||
				!isDiagnosticReceiptAgreement(d.Version, AgreementContentHash(d.Body)) {
				return ErrAgreementReservedContent
			}
		}
		r = entity.AgreementRelease{Scope: s.Scope, DraftID: id, Revision: rev, Version: d.Version, Summary: d.Summary, Body: d.Body, PublishedAt: time.Now().UTC()}
		if e := tx.Create(&r).Error; e != nil {
			return e
		}
		if e := tx.Model(&h).Update("release_id", r.ID).Error; e != nil {
			return e
		}
		return (AgreementStore{DB: tx, Scope: s.Scope}).DeleteDraft(id)
	})
	return
}
func (s AgreementStore) Current() (r entity.AgreementRelease, err error) {
	if s.Scope == "" {
		s.Scope = ClientKindExtension
	}
	head, e := publicationHead(s.DB, s.Scope, "")
	if e != nil {
		return r, e
	}
	return agreementDecisionRelease(s.DB, head)
}

// The public ID is never accepted as proof. Only this independently random, scoped
// secret authorizes a server-issued logical installation (not a physical fingerprint).
func (s AgreementStore) Enroll() (entity.AgreementDevice, string, error) {
	if AgreementHeadID(s.Scope) == 0 {
		return entity.AgreementDevice{}, "", ErrAgreementInput
	}
	// Do not send a failed candidate's SQL arguments to the logger. The
	// only retried failure is a duplicate server-generated primary ID,
	// before a public ID or proof has been returned to a caller.
	insert := s.DB.Session(&gorm.Session{Logger: s.DB.Logger.LogMode(gormlog.Silent)})
	for attempt := 0; ; attempt++ {
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return entity.AgreementDevice{}, "", err
		}
		id, err := uuid.NewRandom()
		if err != nil {
			return entity.AgreementDevice{}, "", err
		}
		secret := "agd_" + base64.RawURLEncoding.EncodeToString(raw[:])
		d := entity.AgreementDevice{ID: id.String(), SecretHash: agreementDigest(secret), ClientKind: scopeKind(s.Scope)}
		write := insert
		// Avoid aborting an enclosing PostgreSQL transaction on an ID collision.
		// A conflict on the proof hash must still fail immediately.
		if write.Dialector.Name() == "postgres" {
			write = write.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true})
		}
		result := write.Create(&d)
		err = result.Error
		if err == nil {
			if write.Dialector.Name() != "postgres" || result.RowsAffected == 1 {
				return d, secret, nil
			}
			err = gorm.ErrDuplicatedKey
		} else if !agreementEnrollmentIDCollision(err) {
			return entity.AgreementDevice{}, "", err
		}
		if attempt != 0 {
			logger.SysWarn("agreement enrollment: unissued installation ID collision; retry exhausted")
			return entity.AgreementDevice{}, "", err
		}
		logger.SysWarn("agreement enrollment: unissued installation ID collision; retry once")
	}
}

func agreementEnrollmentIDCollision(err error) bool {
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		const primaryKeyConstraint = 1555 // SQLITE_CONSTRAINT_PRIMARYKEY
		return sqliteErr.Code() == primaryKeyConstraint &&
			strings.HasSuffix(sqliteErr.Error(), "UNIQUE constraint failed: agreement_devices.id (1555)")
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
		return strings.HasSuffix(mysqlErr.Message, " for key 'PRIMARY'") ||
			strings.HasSuffix(mysqlErr.Message, " for key 'agreement_devices.PRIMARY'")
	}
	// The SQLite/MySQL drivers report the constraint before error
	// translation. If the constraint name is unavailable, fail closed.
	return false
}

func agreementDigest(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// Allow an anonymous installation, or require an actual account/lease proof. A
// bound installation always needs BOTH proofs; an invalid supplied proof never
// falls back to anonymous. Device registration, heartbeat and billing are not run.
func agreementPrincipal(tx *gorm.DB, c AgreementCredentials, lock string) (d entity.AgreementDevice, owner *int32, kind string, tokenID int32, err error) {
	if !strings.HasPrefix(c.Secret, "agd_") || len(c.Secret) != 47 {
		return d, nil, "", 0, ErrAgreementProof
	}
	q := tx
	if lock != "" {
		q = q.Clauses(clause.Locking{Strength: lock})
	}
	if e := q.Where("secret_hash = ?", agreementDigest(c.Secret)).First(&d).Error; e != nil {
		if errors.Is(e, gorm.ErrRecordNotFound) {
			e = ErrAgreementProof
		}
		return d, nil, "", 0, e
	}
	kind = ClientKindUnknown
	if c.Authorization != "" || c.Identity != "" {
		parts := strings.Fields(c.Authorization)
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			return d, nil, "", 0, ErrAgreementProof
		}
		var id int32
		var e error
		if c.Identity != "" {
			id, e = ResolveLeasedDiagnosticOwner(tx, c.Authorization, c.Identity, c.IP)
			kind = ClientKindExamClient
		} else {
			var ctx AccessTokenAuthContext
			ctx, e = ResolveAccessTokenFromBasicAuth(tx, c.Authorization)
			id, tokenID = ctx.User.ID, ctx.AccessToken.ID
			// A normal key proves the account, not the software that sent it.
		}
		if e != nil {
			if errors.Is(e, ErrInvalidAccessTokenAuthorization) {
				e = ErrAgreementProof
			}
			return d, nil, "", 0, e
		}
		if id <= 0 {
			return d, nil, "", 0, ErrAgreementProof
		}
		owner = &id
	}
	if d.UserID != nil && (owner == nil || *owner != *d.UserID) {
		return d, nil, "", 0, ErrAgreementProof
	}
	return
}
func (s AgreementStore) Status(c AgreementCredentials) (AgreementStatus, error) {
	current, err := s.effectiveDecision(c)
	if err != nil {
		return AgreementStatus{NeedsAcceptance: true}, err
	}
	state := current.state
	return AgreementStatus{Version: state.Version, DeviceID: state.DeviceID,
		NeedsAcceptance: !state.Accepted, ContentHash: state.ContentHash, AcceptedAt: current.acceptedAt()}, nil
}

func (s AgreementStore) Accept(c AgreementCredentials, version string) (receipt entity.AgreementConsent, err error) {
	// The old version-only endpoint cannot prove which of several v1.0
	// documents was displayed. Typed installations use decisions + digest.
	if s.Scope != "" {
		return receipt, ErrAgreementConflict
	}
	if !agreementVersion.MatchString(version) {
		return receipt, ErrAgreementInput
	}
	ip, e := netip.ParseAddr(c.IP)
	if e != nil || ip.Zone() != "" {
		return receipt, ErrAgreementInput
	}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		// Shared read lock prevents the current version from advancing between check
		// and consent commit; lock the device before binding it or reading its receipt.
		h, e := agreementDecisionHead(tx, s.Scope)
		if e != nil {
			return e
		}
		d, owner, kind, _, e := agreementPrincipal(tx, c, "UPDATE")
		if e != nil {
			return e
		}
		// A version-only consent does not prove that an exam installation
		// reviewed the current document. Exam only uses explicit decisions.
		if kind == ClientKindExamClient || d.ClientKind == ClientKindExamClient {
			return ErrAgreementProof
		}
		if h.ReleaseID == 0 {
			return gorm.ErrRecordNotFound
		}
		var r entity.AgreementRelease
		if e = tx.First(&r, h.ReleaseID).Error; e != nil {
			return e
		}
		if r.Version != version {
			return ErrAgreementConflict
		}
		// A version-only client cannot express a fresh decision or distinguish a
		// replay after withdrawal. It can still read the effective GET status.
		if _, decided, e := latestAgreementDecision(tx, r.ID, d.ID); e != nil {
			return e
		} else if decided {
			return ErrAgreementConflict
		}
		if e = bindAgreementConsent(tx, d, owner, kind); e != nil {
			return e
		}
		var found []entity.AgreementConsent
		if e = tx.Where("release_id = ? AND device_id = ?", r.ID, d.ID).Limit(1).Find(&found).Error; e != nil {
			return e
		}
		if len(found) > 0 {
			receipt = found[0]
			return nil
		}
		receipt = entity.AgreementConsent{ReleaseID: r.ID, Version: r.Version, DeviceID: d.ID, UserID: owner, ClientKind: kind, IP: ip.Unmap().String(), AcceptedAt: time.Now().UTC()}
		if e = tx.Create(&receipt).Error; e != nil {
			return e
		}
		// Read back database timestamp precision so a response-lost retry is identical.
		return tx.First(&receipt, receipt.ID).Error
	})
	return
}

// Called with the proven device locked. A change of release or withdrawal
// never makes an existing ordinary proof a fresh exam installation.
func agreementExamScopeAllowed(tx *gorm.DB, d entity.AgreementDevice) (bool, error) {
	if d.ClientKind != ClientKindExamClient && (d.UserID != nil || d.ClientKind != ClientKindUnknown) {
		return false, nil
	}
	for _, row := range []any{&entity.AgreementConsent{}, &entity.AgreementDecision{}} {
		q := tx.Where("device_id = ?", d.ID)
		if d.ClientKind == ClientKindExamClient {
			// Historical conversions may already be labelled exam; retain
			// their audit records but do not let mixed proofs mutate or upload.
			q = q.Where("client_kind <> ?", ClientKindExamClient)
		}
		q = q.Select("id").Limit(1).Find(row)
		if q.Error != nil || q.RowsAffected != 0 {
			return false, q.Error
		}
	}
	return true, nil
}

// Withdrawals never bind an installation. A later account-authenticated
// decision cannot rewrite the principal on a previous typed receipt.
func bindAgreementConsent(tx *gorm.DB, d entity.AgreementDevice, owner *int32, kind string) error {
	if d.ClientKind == ClientKindUnknown && (kind == ClientKindExtension || kind == AgreementNativeBrowser) {
		if err := tx.Model(&d).Update("client_kind", kind).Error; err != nil {
			return err
		}
	}
	if d.UserID == nil && owner != nil {
		if err := tx.Model(&d).Updates(map[string]any{"user_id": *owner, "client_kind": kind}).Error; err != nil {
			return err
		}
		if kind == ClientKindUnknown {
			return tx.Model(&entity.AgreementConsent{}).Where("device_id = ? AND user_id IS NULL", d.ID).Update("user_id", *owner).Error
		}
	}
	return nil
}
