package controller

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestAgreementPublicContactsAndOfficialPublish(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	rawDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	rawDB.SetMaxOpenConns(1)
	defer rawDB.Close()
	if err := registry.EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&entity.Log{}, &entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.SystemSetting{Key: "unrelated_fixture_config", Value: "must-not-be-public"}).Error; err != nil {
		t.Fatal(err)
	}
	oldDB := agreementDB
	agreementDB = func() *gorm.DB { return db }
	defer func() { agreementDB = oldDB }()
	r := gin.New()
	if err := r.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	role := ""
	r.Use(func(c *gin.Context) {
		if role != "" {
			c.Set("user", &entity.User{ID: 9, Username: "test admin", Role: role})
		}
		c.Next()
	})
	r.GET("/contacts", AgreementPublicContacts)
	r.GET("/admin/contacts", AgreementAdminContacts)
	r.PUT("/admin/contacts", UpdateAgreementAdminContacts)
	r.GET("/admin/template", AgreementDiagnosticTemplate)
	r.GET("/current", CurrentAgreement)
	r.POST("/drafts", CreateAgreementDraft)
	r.POST("/drafts/:id/publish", PublishAgreementDraft)
	call := func(method, path, body string, code int) string {
		t.Helper()
		req := httptest.NewRequest(method, "https://fixture.invalid"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.7:5099"
		got := httptest.NewRecorder()
		r.ServeHTTP(got, req)
		if got.Code != code {
			t.Fatalf("%s %s status = %d, want %d (%s)", method, path, got.Code, code, got.Body)
		}
		if method == "GET" && path == "/contacts" && got.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("public catalog may not cache removed contact information")
		}
		return got.Body.String()
	}
	empty := `{"channels":[]}`
	if got := call("GET", "/contacts", "", 200); got != empty {
		t.Fatal("no contact should be invented", got)
	}
	call("PUT", "/contacts", empty, 404)
	call("PUT", "/admin/contacts", empty, 401)
	call("GET", "/admin/template", "", 401)
	role = "user"
	call("GET", "/admin/contacts", "", 403)
	call("PUT", "/admin/contacts", empty, 403)
	role = "admin"
	var flexible entity.AgreementContent
	if json.Unmarshal([]byte(call("GET", "/admin/template?version=v1.2-retention", "", 200)), &flexible) != nil || flexible.Version != "v1.0" || !strings.Contains(flexible.Body, "无限期保留") {
		t.Fatal("configurable template unavailable")
	}
	body := call("GET", "/admin/template", "", 200)
	var tpl entity.AgreementContent
	if json.Unmarshal([]byte(body), &tpl) != nil || tpl != flexible || tpl != service.ApprovedDiagnosticAgreementTemplate() ||
		!strings.Contains(tpl.Body, "\n版本：v1.0\n") || strings.Contains(strings.ToLower(tpl.Body), "tiku") ||
		!strings.Contains(tpl.Body, "题库配置、题库状态和答题设置将暂时停用") ||
		!service.IsApprovedDiagnosticAgreement(tpl.Version, service.AgreementContentHash(tpl.Body)) ||
		service.IsApprovedDiagnosticAgreement(tpl.Version, service.AgreementContentHash(tpl.Body+"\n")) ||
		service.IsApprovedDiagnosticAgreement("unapproved", service.AgreementContentHash(tpl.Body)) {
		t.Fatal("template's exact version and body hash must bind the T08 authorization gate")
	}
	for _, rule := range []string{
		"故障", "24 小时", "默认按服务端接收时间保留 7 天", "10 GB", "无限期保留", "单独签收", "查询服务器状态", "不能单独关闭",
		"按设备 ID 去重", "从首次写入历史记录起，服务端就使用密钥", "根据设备 ID 和小时段生成单向去重标识", "不同小时段的标识不同",
		"历史表不保存原始设备 ID", "不保存与账号、绑定记录、扩展安装或当前状态的关联", "状态快照不计入",
		"设备解绑时", "扩展安装的关联、最近上报状态及精确接收时间", "退出个人画像和当前状态统计",
		"30 个北京时间自然日", "清除具体日期", "仅长期保留去重标识和小时段", "重新绑定后", "解绑前的状态不会恢复",
		"仅适用于扩展开关画像", "不改变设备管理、独立协议签收回执或诊断日志的保存规则", "不能保证绝对匿名",
		"不保存逐次开关明细", "关闭普通浏览器扩展的学习工具不会撤回协议同意", "不再自动连接题库服务器",
		"Windows 多浏览器客户端按设备 ID 签收", "阅读和签收设备协议无须访问令牌",
		"普通浏览器扩展和 Windows 多浏览器客户端在您签收当前设备协议后，按服务端策略自动开启",
		"未签收或撤回同意后，不回传", "设备签收不代替业务访问或上传所需的有效凭据", "仅通过 HTTPS 上传",
		"创建者须单独签收", "交付脚本前告知实际使用者", "包括静默启动", "按管理员策略自动向第一方题库服务回传",
		"不采集题目、答案或页面内容", "无须另行签收或手动发送", "没有独立的回传开关",
		"运行凭据和租约均有效并与该脚本匹配", "停用或撤销脚本使授权失效后", "不会自动补签本协议或扩大回传权限",
		"/agreement-support", "received_at", "不用于营销",
	} {
		if !strings.Contains(tpl.Body, rule) {
			t.Fatalf("approved notice is missing %s", rule)
		}
	}
	call("GET", "/current", "", 404)
	save := func(content entity.AgreementContent) string {
		t.Helper()
		raw, e := json.Marshal(content)
		if e != nil {
			t.Fatal(e)
		}
		var d entity.AgreementDraft
		if json.Unmarshal([]byte(call("POST", "/drafts", string(raw), 200)), &d) != nil || d.ID == 0 || d.Revision != 1 {
			t.Fatal("missing saved draft")
		}
		return "/drafts/" + strconv.FormatInt(d.ID, 10) + "/publish"
	}
	mutated := tpl
	mutated.Body += "different text"
	const pub = `{"revision":1}`
	if got := call("POST", save(mutated), pub, 400); !strings.Contains(got, `"code":"reserved_version_content_mismatch"`) {
		t.Fatalf("a modified reserved version needs an actionable error: %s", got)
	}
	publish := save(tpl)
	call("POST", publish, pub, 200)
	if got := call("GET", "/contacts", "", 200); got != empty {
		t.Fatal("publishing must not create a contact", got)
	}
	call("GET", "/current", "", 200)
	for _, invalid := range []string{
		`{"channels":null}`,
		`{"channels":[],"token":"no"}`,
		`{"channels":[{"kind":"wechat_official","value":"<img>"}]}`,
		`{"channels":[{"kind":"wecom","value":"https://example.invalid/webhook"}]}`,
		`{"channels":[{"kind":"email","value":"good@example.invalid\r\nBCC: bad@example.invalid"}]}`,
		`{"channels":[{"kind":"wecom","value":"客服"},{"kind":"wecom","value":"重复"}]}`,
	} {
		call("PUT", "/admin/contacts", invalid, 400)
	}
	contacts := `{"channels":[{"kind":"email","value":"fixture@example.invalid"},{"kind":"wecom","value":"企业客服"},{"kind":"wechat_official","value":"公众号客服"}]}`
	if wrote := call("PUT", "/admin/contacts", contacts, 200); wrote != contacts {
		t.Fatal("unexpected write receipt")
	}
	call("POST", publish, pub, 200)
	role = ""
	if got := call("GET", "/contacts", "", 200); got != contacts {
		t.Fatal("anonymous response must contain the three configured channels and nothing else")
	}
	current := call("GET", "/current", "", 200)
	var shown struct {
		Version string `json:"version"`
		Body    string `json:"body"`
		Hash    string `json:"content_hash"`
	}
	if json.Unmarshal([]byte(current), &shown) != nil || shown.Body != tpl.Body ||
		!service.IsApprovedDiagnosticAgreement(shown.Version, shown.Hash) ||
		!strings.Contains(current, `"needsAcceptance":null`) {
		t.Fatal("published body is shared, not an automatic consent")
	}
	role = "admin"
	call("PUT", "/admin/contacts", empty, 200)
	if got := call("GET", "/contacts", "", 200); got != empty {
		t.Fatal("removing the last contact must be supported", got)
	}
	call("PUT", "/admin/contacts", contacts, 200)
	if err := db.Migrator().DropTable(&entity.Log{}); err != nil {
		t.Fatal(err)
	}
	call("PUT", "/admin/contacts", `{"channels":[{"kind":"email","value":"uncommitted@example.invalid"}]}`, 503)
	role = ""
	if got := call("GET", "/contacts", "", 200); got != contacts {
		t.Fatal("failed admin audit must roll back contact mutation")
	}
}
