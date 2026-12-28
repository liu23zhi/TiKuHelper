package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"golang.org/x/time/rate"
	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

const agreementDeviceHeader = "X-Agreement-Device"
const agreementStatusWithTime = "application/vnd.tikuhelper.agreement-status+json"

var agreementDB = scriptDB

// Device enrollment and anonymous Web consent each limit their own writes
// even when the optional general API quota is off.
type agreementEnrollmentBudget struct {
	seed    maphash.Seed
	global  *rate.Limiter
	buckets [1024]*rate.Limiter
}

func newAgreementEnrollmentBudget() *agreementEnrollmentBudget {
	b := &agreementEnrollmentBudget{seed: maphash.MakeSeed(), global: rate.NewLimiter(rate.Every(10*time.Second), 12)}
	// Fixed-size buckets avoid retaining every previously observed remote address.
	for i := range b.buckets {
		b.buckets[i] = rate.NewLimiter(rate.Every(5*time.Minute), 3)
	}
	return b
}
func (b *agreementEnrollmentBudget) allow(ip string) bool {
	i := maphash.String(b.seed, ip) % uint64(len(b.buckets))
	return b.buckets[i].Allow() && b.global.Allow()
}

var enrollmentBudget = newAgreementEnrollmentBudget()

func agreementFail(c *gin.Context, op string, err error) {
	agreementFailureAt(c, op, "database", err)
}

// Drivers can include row values and filenames in their error strings.
// Report only the failing stage and a stable category or numeric driver code.
func agreementRecordFailureKind(err error) string {
	var maria *mysql.MySQLError
	var sqlite interface{ Code() int }
	switch {
	case errors.As(err, &maria):
		return fmt.Sprintf("mysql_%d", maria.Number)
	case errors.As(err, &sqlite):
		return fmt.Sprintf("sqlite_%d", sqlite.Code())
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case strings.Contains(err.Error(), "sql: Scan error"):
		return "scan"
	default:
		return "other"
	}
}

func agreementFailureAt(c *gin.Context, op, stage string, err error) {
	code, status := "unavailable", 503
	switch {
	case errors.Is(err, service.ErrAgreementProof):
		code, status = "proof_required", 401
	case errors.Is(err, service.ErrAgreementReservedContent):
		code, status = "reserved_version_content_mismatch", 400
	case errors.Is(err, service.ErrAgreementVersionPublished):
		code, status = "version_already_published", 409
	case errors.Is(err, service.ErrAgreementInput):
		code, status = "invalid_request", 400
	case errors.Is(err, service.ErrAgreementConflict):
		code, status = "version_conflict", 409
	case errors.Is(err, gorm.ErrRecordNotFound):
		code, status = "not_found", 404
	}
	if op == "records" && status == http.StatusServiceUnavailable {
		logger.SysError(fmt.Sprintf("agreement_records_unavailable reason=%s cause=%s requestId=%s",
			stage, agreementRecordFailureKind(err), c.GetString("transport_request_id")))
		c.JSON(status, gin.H{"operation": op, "code": code, "reason": stage})
		return
	}
	c.JSON(status, gin.H{"operation": op, "code": code})
}
func agreementJSON(c *gin.Context, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 300<<10))
	dec.DisallowUnknownFields()
	if e := dec.Decode(dst); e != nil {
		return service.ErrAgreementInput
	}
	var extra any
	if e := dec.Decode(&extra); e != io.EOF {
		return service.ErrAgreementInput
	}
	return nil
}
func agreementStore(c *gin.Context, op string) (service.AgreementStore, bool) {
	c.Header("Cache-Control", "no-store")
	if (op != "fetch" || c.GetHeader(agreementDeviceHeader) != "" || c.GetHeader("Authorization") != "" || c.GetHeader("X-Script-Identity") != "") && agreementSource(c) == "" {
		c.JSON(503, gin.H{"operation": op, "code": "source_unavailable"})
		return service.AgreementStore{}, false
	}
	db := agreementDB()
	if db == nil {
		agreementFail(c, op, errors.New("no db"))
		return service.AgreementStore{}, false
	}
	scope := service.ClientKindExtension
	admin := strings.HasPrefix(c.Request.URL.Path, "/api/admin/agreements")
	if admin || op == "fetch" {
		query, err := url.ParseQuery(c.Request.URL.RawQuery)
		if err != nil && admin {
			agreementFail(c, op, service.ErrAgreementInput)
			return service.AgreementStore{}, false
		}
		if values, exists := query["scope"]; exists {
			if len(values) != 1 || values[0] == "" || service.AgreementHeadID(values[0]) == 0 {
				agreementFail(c, op, service.ErrAgreementInput)
				return service.AgreementStore{}, false
			}
			scope = values[0]
		}
	}
	if !admin {
		values := c.Request.Header.Values("X-Client-Mode")
		if len(values) > 0 {
			if len(values) != 1 || (values[0] != service.ClientKindExtension && values[0] != service.AgreementNativeBrowser && values[0] != service.ClientKindExamClient) ||
				c.Query("scope") != "" && c.Query("scope") != values[0] {
				agreementFail(c, op, service.ErrAgreementInput)
				return service.AgreementStore{}, false
			}
			scope = values[0]
		}
		if c.GetHeader("X-Script-Identity") != "" {
			scope = service.ClientKindExamClient
		}
	}
	store, err := service.ClientAgreementStore(db.WithContext(c.Request.Context()), scope)
	if err != nil {
		agreementFail(c, op, err)
		return service.AgreementStore{}, false
	}
	return store, true
}
func agreementTLS(c *gin.Context, op string) bool {
	if c.Request.TLS != nil || c.GetBool(scriptProxyHTTPSKey) {
		return true
	}
	c.JSON(403, gin.H{"operation": op, "code": "https_required"})
	return false
}
func agreementProof(c *gin.Context) service.AgreementCredentials {
	return service.AgreementCredentials{BusinessDevice: c.GetHeader("X-Device-Id"), Secret: c.GetHeader(agreementDeviceHeader), Authorization: c.GetHeader("Authorization"), Identity: c.GetHeader("X-Script-Identity"), IP: agreementSource(c)}
}
func EnrollAgreementDevice(c *gin.Context) {
	const op = "enroll"
	s, ok := agreementStore(c, op)
	if !ok || !ordinaryAgreementTransport(c, op) {
		return
	}
	if c.Request.ContentLength != 0 || c.Request.URL.RawQuery != "" {
		agreementFail(c, op, service.ErrAgreementInput)
		return
	}
	if !enrollmentBudget.allow(agreementSource(c)) {
		c.Header("Retry-After", "300")
		c.JSON(429, gin.H{"operation": op, "code": "rate_limited"})
		return
	}
	d, secret, e := s.Enroll()
	if e != nil {
		agreementFail(c, op, e)
		return
	}
	c.JSON(201, gin.H{"deviceId": d.ID, "deviceCredential": secret})
}
func CurrentAgreement(c *gin.Context) {
	const op = "fetch"
	s, ok := agreementStore(c, op)
	if !ok {
		return
	}
	var need *bool
	var r entity.AgreementRelease
	var e error
	cred := agreementProof(c)
	if cred.Secret != "" || cred.Authorization != "" || cred.Identity != "" {
		if !ordinaryAgreementTransport(c, op) {
			return
		}
		st, err := s.Status(cred)
		if err != nil {
			agreementFail(c, op, err)
			return
		}
		need = &st.NeedsAcceptance
		e = s.DB.Where("client_scope = ? AND version = ?", s.Scope, st.Version).First(&r).Error
	} else {
		r, e = s.Current()
	}
	if e != nil {
		agreementFail(c, op, e)
		return
	}
	// ParseQuery can return partial values alongside an error; never use them.
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		agreementFail(c, op, service.ErrAgreementInput)
		return
	}
	if versions, pinned := query["version"]; pinned {
		if len(versions) != 1 || versions[0] == "" {
			agreementFail(c, op, service.ErrAgreementInput)
			return
		}
		if versions[0] != r.Version {
			agreementFail(c, op, service.ErrAgreementConflict)
			return
		}
	}
	c.JSON(200, gin.H{"type": "user_agreement", "version": r.Version, "summary": r.Summary, "body": r.Body, "publishedAt": r.PublishedAt, "needsAcceptance": need, "content_hash": service.AgreementContentHash(r.Body)})
}
func AgreementDeviceStatus(c *gin.Context) {
	const op = "status"
	c.Writer.Header().Add("Vary", "Accept")
	s, ok := agreementStore(c, op)
	if !ok || !ordinaryAgreementTransport(c, op) {
		return
	}
	if c.Request.URL.RawQuery != "" {
		agreementFail(c, op, service.ErrAgreementInput)
		return
	}
	st, e := s.Status(agreementProof(c))
	if e != nil {
		agreementFail(c, op, e)
		return
	}
	// Native clients require the historical four-field JSON object. Include
	// the device's effective acceptance time only on explicit negotiation.
	if values := c.Request.Header.Values("Accept"); len(values) == 1 && values[0] == agreementStatusWithTime {
		c.JSON(200, struct {
			service.AgreementStatus
			AcceptedAt *time.Time `json:"acceptedAt,omitempty"`
		}{AgreementStatus: st, AcceptedAt: st.AcceptedAt})
		return
	}
	c.JSON(200, st)
}
func SubmitAgreement(c *gin.Context) {
	const op = "submit"
	s, ok := agreementStore(c, op)
	if !ok || !ordinaryAgreementTransport(c, op) {
		return
	}
	var in struct {
		Version string `json:"version"`
	}
	if e := agreementJSON(c, &in); e != nil {
		agreementFail(c, op, e)
		return
	}
	r, e := s.Accept(agreementProof(c), in.Version)
	if e != nil {
		agreementFail(c, op, e)
		return
	}
	// No peer/user audit details in client responses.
	c.JSON(200, gin.H{"accepted": true, "version": r.Version, "deviceId": r.DeviceID, "acceptedAt": r.AcceptedAt})
}

type agreementAdminOp func(*gin.Context, service.AgreementStore) (any, error)

func agreementAdmin(name string, action int32, op agreementAdminOp) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !requireAdmin(c) {
			return
		}
		s, ok := agreementStore(c, name)
		if !ok {
			return
		}
		user, _ := currentOperator(c)
		var out any
		failureStage := "database"
		if name == "records" {
			// Suppress the raw SQL trace, not the mandatory transactional audit.
			s.DB = s.DB.Session(&gorm.Session{Logger: gormlog.Discard})
		}
		e := s.DB.Transaction(func(tx *gorm.DB) error {
			var err error
			out, err = op(c, service.AgreementStore{DB: tx, Scope: s.Scope})
			if err != nil {
				failureStage = "query"
				return err
			}
			target := c.Param("id")
			if d, ok := out.(entity.AgreementDraft); ok {
				if name == "copy_to_draft" {
					target = fmt.Sprintf("release=%s draft=%d", target, d.ID)
				} else {
					target = strconv.FormatInt(d.ID, 10)
				}
			}
			if ids, ok := out.([]int64); ok {
				target = fmt.Sprint(ids)
			}
			err = service.WriteAccountAuditWithDB(tx, service.AccountAuditEvent{Module: "agreement", Action: action, UserID: user.ID, Username: user.Username, Description: fmt.Sprintf("协议 %s %s", name, target), ClientIP: agreementSource(c), CorrelationID: c.GetString("transport_request_id")})
			if err != nil {
				failureStage = "audit"
			}
			return err
		})
		if e != nil {
			agreementFailureAt(c, name, failureStage, e)
			return
		}
		c.JSON(200, out)
	}
}
func agreementID(c *gin.Context) (int64, error) {
	i, e := strconv.ParseInt(c.Param("id"), 10, 64)
	if e != nil || i <= 0 {
		return 0, service.ErrAgreementInput
	}
	return i, nil
}
func agreementPage(c *gin.Context) (limit, offset int, err error) {
	limit, e := strconv.Atoi(c.DefaultQuery("limit", "25"))
	offset, e2 := strconv.Atoi(c.DefaultQuery("offset", "0"))
	if e != nil || e2 != nil || limit < 1 || limit > 100 || offset < 0 || offset > 1000000 {
		return 0, 0, service.ErrAgreementInput
	}
	return
}

var AgreementDrafts = agreementAdmin("list_drafts", logActionSearch, func(c *gin.Context, s service.AgreementStore) (any, error) {
	l, o, e := agreementPage(c)
	if e != nil {
		return nil, e
	}
	var rows []entity.AgreementDraft
	e = s.DB.Where("client_scope = ?", s.Scope).Omit("body").Order("id DESC").Limit(l).Offset(o).Find(&rows).Error
	return rows, e
})
var AgreementDraftPreview = agreementAdmin("preview", logActionSearch, func(c *gin.Context, s service.AgreementStore) (any, error) {
	id, e := agreementID(c)
	if e != nil {
		return nil, e
	}
	var d entity.AgreementDraft
	e = s.DB.Where("client_scope = ?", s.Scope).First(&d, id).Error
	return gin.H{"draft": d, "type": "user_agreement", "audience": "all_devices"}, e
})

func agreementDraftInput(c *gin.Context, s service.AgreementStore) (any, error) {
	var in struct {
		entity.AgreementContent
		Revision int64 `json:"revision"`
	}
	if e := agreementJSON(c, &in); e != nil {
		return nil, e
	}
	var id int64
	if c.Request.Method == http.MethodPut {
		var e error
		id, e = agreementID(c)
		if e != nil {
			return nil, e
		}
	}
	return s.SaveDraft(id, in.Revision, in.AgreementContent)
}

var CreateAgreementDraft = agreementAdmin("create", logActionCreate, agreementDraftInput)
var EditAgreementDraft = agreementAdmin("edit", logActionUpdate, agreementDraftInput)
var RemoveAgreementDraft = agreementAdmin("delete", logActionDelete, func(c *gin.Context, s service.AgreementStore) (any, error) {
	id, e := agreementID(c)
	if e != nil {
		return nil, e
	}
	return gin.H{"deleted": id}, s.DeleteDraft(id)
})
var PublishAgreementDraft = agreementAdmin("publish", logActionUpdate, func(c *gin.Context, s service.AgreementStore) (any, error) {
	id, e := agreementID(c)
	if e != nil {
		return nil, e
	}
	var in struct {
		Revision int64 `json:"revision"`
	}
	if e = agreementJSON(c, &in); e != nil {
		return nil, e
	}
	return s.Publish(id, in.Revision)
})

// AgreementReleaseDiff 在 AgreementReleaseDiff 的 init 里赋值（见下方 diff 段）。
var AgreementReleaseDiff gin.HandlerFunc

var AgreementHistory = agreementAdmin("history", logActionSearch, func(c *gin.Context, s service.AgreementStore) (any, error) {
	l, o, e := agreementPage(c)
	if e != nil {
		return nil, e
	}
	var rows []entity.AgreementRelease
	e = s.DB.Where("client_scope = ?", s.Scope).Omit("body").Order("id DESC").Limit(l).Offset(o).Find(&rows).Error
	return rows, e
})

// AgreementReleaseDiff 对比两个已保存协议版本，只读（D04 / B1）。
//
// 为什么放在 agreementAdmin 包装器里而不是手写 handler：它已经处理了
// 管理员鉴权、事务、审计日志与错误码映射（gorm.ErrRecordNotFound → 404、
// service.ErrAgreementInput → 400）。手写一套只会漏掉其中一两项。
//
// # 参数
//
// from / to 都要给，**刻意不提供「默认比最新两个」**：默认行为会让管理员
// 以为自己在看 A/B，实际看的是别的两版。宁可 400。
//
// # 响应
//
// 只回变更行，不回正文全文。把两份 body 都塞进响应会让一份 100 KB 的协议
// 在接口里传输两遍，并把「哪些行变了」推给前端算。
func init() {
	AgreementReleaseDiff = agreementAdmin("diff", logActionSearch, func(c *gin.Context, s service.AgreementStore) (any, error) {
		from, e := agreementReleaseIDQuery(c, "from")
		if e != nil {
			return nil, e
		}
		to, e := agreementReleaseIDQuery(c, "to")
		if e != nil {
			return nil, e
		}
		var oldRelease, newRelease entity.AgreementRelease
		// 分两次查是为了把「哪一侧缺失」体现在错误上：只报一个 not_found
		// 会让管理员在两版之间反复猜。
		if e := s.DB.Where("client_scope = ?", s.Scope).First(&oldRelease, from).Error; e != nil {
			return nil, fmt.Errorf("from 版本不存在：%w", e)
		}
		if e := s.DB.Where("client_scope = ?", s.Scope).First(&newRelease, to).Error; e != nil {
			return nil, fmt.Errorf("to 版本不存在：%w", e)
		}
		diff := service.DiffAgreementBody(oldRelease.Body, newRelease.Body)
		return gin.H{
			"from":    gin.H{"id": oldRelease.ID, "version": oldRelease.Version, "published_at": oldRelease.PublishedAt},
			"to":      gin.H{"id": newRelease.ID, "version": newRelease.Version, "published_at": newRelease.PublishedAt},
			"changes": diff.Changes,
			"added":   diff.Added,
			"removed": diff.Removed,
		}, nil
	})
}

// agreementReleaseIDQuery 读取并校验一个正整数版本 id。
//
// 0、负数、非数字一律 ErrAgreementInput（→400）：不能落到
// gorm.ErrRecordNotFound（→404），那会把「参数写错」说成「版本不存在」。
func agreementReleaseIDQuery(c *gin.Context, name string) (int64, error) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return 0, fmt.Errorf("%w：缺少 %s", service.ErrAgreementInput, name)
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%w：%s 必须是正整数", service.ErrAgreementInput, name)
	}
	return id, nil
}

var AgreementReleaseDetail = agreementAdmin("release", logActionSearch, func(c *gin.Context, s service.AgreementStore) (any, error) {
	id, e := agreementID(c)
	if e != nil {
		return nil, e
	}
	var r entity.AgreementRelease
	e = s.DB.Where("client_scope = ?", s.Scope).First(&r, id).Error
	return r, e
})

var CopyAgreementReleaseToDraft = agreementAdmin("copy_to_draft", logActionCreate, func(c *gin.Context, s service.AgreementStore) (any, error) {
	id, e := agreementID(c)
	if e != nil {
		return nil, e
	}
	if c.Request.ContentLength != 0 || (c.Request.URL.RawQuery != "" && (len(c.Request.URL.Query()) != 1 || c.Query("scope") == "")) {
		return nil, service.ErrAgreementInput
	}
	return s.CopyReleaseToDraft(id)
})

var AgreementAuditRecords = agreementAdmin("records", logActionSearch, func(c *gin.Context, s service.AgreementStore) (any, error) {
	l, o, e := agreementPage(c)
	if e != nil {
		return nil, e
	}
	f := service.AgreementFilter{Limit: l, Offset: o, DeviceID: c.Query("deviceId"), ClientKind: c.Query("clientKind"), Version: c.Query("version")}
	if a, ok := c.GetQuery("accepted"); ok {
		if a != "true" && a != "false" {
			return nil, service.ErrAgreementInput
		}
		v := a == "true"
		f.Accepted = &v
	}
	if u, ok := c.GetQuery("userId"); ok {
		if u == "unbound" {
			f.Unbound = true
		} else {
			v, e := strconv.ParseInt(u, 10, 32)
			if e != nil || v <= 0 {
				return nil, service.ErrAgreementInput
			}
			id := int32(v)
			f.UserID = &id
		}
	}
	query, e := url.ParseQuery(c.Request.URL.RawQuery)
	if e != nil {
		return nil, service.ErrAgreementInput
	}
	if f.AcceptedFrom, e = agreementRecordBound(query, "accepted_from"); e != nil {
		return nil, e
	}
	if f.AcceptedTo, e = agreementRecordBound(query, "accepted_to"); e != nil {
		return nil, e
	}
	if values, ok := query["ip"]; ok {
		if len(values) != 1 || values[0] == "" {
			return nil, service.ErrAgreementInput
		}
		f.IP = values[0]
	}
	state, filtered := query["scriptState"]
	if filtered {
		reason, hasReason := query["scriptReason"]
		cursor, hasCursor := query["cursor"]
		if len(state) != 1 || (hasReason && (len(reason) != 1 || reason[0] == "")) ||
			(hasCursor && (len(cursor) != 1 || cursor[0] == "")) {
			return nil, service.ErrAgreementInput
		}
		return s.ExamRecords(f, state[0], query.Get("scriptReason"), query.Get("cursor"))
	}
	if query.Has("scriptReason") || query.Has("cursor") {
		return nil, service.ErrAgreementInput
	}
	return s.Records(f)
})

// time.Parse alone accepts non-RFC3339 forms such as a one-digit hour,
// a comma fraction, or out-of-range numeric zone components.
var agreementRecordTime = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[Tt](?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,9})?(?:[Zz]|[+-](?:[01]\d|2[0-3]):[0-5]\d)$`)

func agreementRecordBound(query url.Values, name string) (*time.Time, error) {
	values, present := query[name]
	if !present {
		return nil, nil
	}
	if len(values) != 1 || !agreementRecordTime.MatchString(values[0]) {
		return nil, service.ErrAgreementInput
	}
	value, err := time.Parse(time.RFC3339Nano, strings.ToUpper(values[0]))
	if err != nil {
		return nil, service.ErrAgreementInput
	}
	return &value, nil
}

var BatchDeleteAgreementDrafts = agreementAdmin("batch_delete", logActionDelete, func(c *gin.Context, s service.AgreementStore) (any, error) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := agreementJSON(c, &in); err != nil {
		return nil, err
	}
	if len(in.IDs) == 0 || len(in.IDs) > 100 {
		return nil, service.ErrAgreementInput
	}
	seen := make(map[int64]bool, len(in.IDs))
	for _, id := range in.IDs {
		if id <= 0 || seen[id] {
			return nil, service.ErrAgreementInput
		}
		seen[id] = true
	}
	res := s.DB.Where("client_scope = ? AND id IN ?", s.Scope, in.IDs).Delete(&entity.AgreementDraft{})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected != int64(len(in.IDs)) {
		return nil, gorm.ErrRecordNotFound
	}
	return in.IDs, nil
})
