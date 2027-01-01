package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestOrdinaryNativePresetProductionRoutes(t *testing.T) {
	const worker = "TEST_ORDINARY_NATIVE_PRESET_WORKER"
	if os.Getenv(worker) == "" {
		dir := t.TempDir()
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestOrdinaryNativePresetProductionRoutes$", "-test.v")
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TMPDIR=" + dir, worker + "=" + dir}
		output, err := cmd.CombinedOutput()
		t.Logf("%s", output)
		if err != nil {
			t.Fatal(err)
		}
		return
	}

	root, err := os.Getwd()
	if err != nil || root != os.Getenv(worker) {
		t.Fatal("not in owned fixture directory")
	}
	t.Setenv("SQL_DSN", "sqlite:"+filepath.Join(root, "preset.db"))

	*logger.LogDir = filepath.Join(root, "logs")
	mgr, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mgr.CloseManager(); err != nil {
			t.Error(err)
		}
		if err := logger.Close(); err != nil {
			t.Error(err)
		}
	})
	db := mgr.GetDB()
	if db.Dialector.Name() != "sqlite" {
		t.Fatal("expected owned SQLite fixture")
	}
	admin := entity.User{ID: 101, Role: "admin", Status: "enabled", Username: "fixture-admin", Password: "fixture-version", RegisterSource: "system"}
	member := entity.User{ID: 102, Role: "user", Status: "enabled", Username: "fixture-member", Password: "fixture-version", RegisterSource: "system"}
	if err := db.Create([]entity.User{admin, member}).Error; err != nil {
		t.Fatal(err)
	}
	const getPath = "/api/ordinary-native-preset"
	const putPath = "/api/admin/ordinary-native-preset"
	const valid = `{"schema":"ordinary-native-options/v1","config":{"dataDir":"C:\\资料\\设备 O'Connor\\","settings":{"common.settings.windows-panel-enabled":false,"common.settings.windows-panel-collapsed":true,"common.settings.windows-panel-top":0,"common.settings.windows-panel-right":10000,"common.settings.windows-panel-width":800,"common.settings.windows-panel-theme":"green"}},"note":"  <em>说明是纯文本</em>\r\n📎  "}`
	gin.SetMode(gin.TestMode)
	router := gin.New()
	SetAPIRouter(router)
	signWebUIForTest(t, router, admin.ID, util.GenerateJwtForUser(admin.ID, admin.Password))
	signWebUIForTest(t, router, member.ID, util.GenerateJwtForUser(member.ID, member.Password))
	request := func(method, path, body, site string, user *entity.User, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", site)
		if user != nil {
			req.AddCookie(&http.Cookie{Name: "tiku_token", Value: util.GenerateJwtForUser(user.ID, user.Password)})
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("%s %s: got HTTP %d, want %d: %s", method, path, out.Code, want, out.Body)
		}
		if out.Code == 200 && out.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected caching: %v", out.Header())
		}
		return out.Body.Bytes()
	}
	const own = "same-origin"
	request("GET", getPath, "", own, nil, 401)
	request("PUT", putPath, valid, own, nil, 401)
	request("PUT", putPath, valid, own, &member, 403)
	request("PUT", putPath, valid, "cross-site", &admin, 403)
	request("PUT", getPath, valid, own, &member, 404)

	assertRows := func(expected int64) {
		t.Helper()
		var count int64
		if err := db.Model(&entity.SystemSetting{}).Where(map[string]any{"key": "ordinary_native_preset_v1"}).Count(&count).Error; err != nil || count != expected {
			t.Fatalf("found %d preset rows, want %d (%v)", count, expected, err)
		}
	}
	defaultResult := request("GET", getPath, "", own, &member, 200)
	if !strings.Contains(string(defaultResult), `"dataDir":"chaoxing_plus_data"`) {
		t.Fatal("missing ordinary default preset")
	}
	assertRows(0)
	assertPreset := func(want string, result []byte) {
		t.Helper()
		var got, expected any
		if json.Unmarshal([]byte(want), &expected) != nil || json.Unmarshal(result, &got) != nil {
			t.Fatalf("invalid JSON: %s", result)
		}
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(expected)
		if string(a) != string(b) {
			t.Fatalf("preset round trip differs: %s != %s", a, b)
		}
	}
	// The old default remains a valid, explicit working-directory relative path.
	explicit := strings.Replace(string(defaultResult), `"dataDir":"chaoxing_plus_data"`, `"dataDir":".data"`, 1)
	assertPreset(explicit, request("PUT", putPath, explicit, own, &admin, 200))
	assertPreset(explicit, request("GET", getPath, "", own, &member, 200))
	legacyShare := strings.Replace(explicit, `"dataDir":".data"`, `"dataDir":"\\\\team\\share\\data"`, 1)
	if err := db.Model(&entity.SystemSetting{}).Where(map[string]any{"key": "ordinary_native_preset_v1"}).Update("value", legacyShare).Error; err != nil {
		t.Fatal(err)
	}
	assertPreset(legacyShare, request("GET", getPath, "", own, &admin, 200))
	request("PUT", putPath, legacyShare, own, &admin, 400)
	assertPreset(valid, request("PUT", putPath, valid, own, &admin, 200))
	for _, pair := range [][2]string{
		{`"note":`, `"note":"duplicate","note":`},
		{`"note":`, `"Note":`},
		{`"note":`, `"argv":[],"note":`},
		{`"note":`, `"note":null,"unused":`},
		{`"schema":"ordinary-native-options/v1"`, `"schema":"ordinary-native-options/v2"`},
		{`"settings":{`, `"settings":{"extra":true,`},
		{`panel-theme`, `panel-unknown`},
		{`"common.settings.windows-panel-theme":"green"`, `"common.settings.windows-panel-theme":"red"`},
		{`"common.settings.windows-panel-enabled":false`, `"common.settings.windows-panel-enabled":null`},
		{`"common.settings.windows-panel-enabled":false`, `"common.settings.windows-panel-enabled":"false"`},
		{`"common.settings.windows-panel-top":0`, `"common.settings.windows-panel-top":-1`},
		{`"common.settings.windows-panel-right":10000`, `"common.settings.windows-panel-right":10001`},
		{`"common.settings.windows-panel-width":800`, `"common.settings.windows-panel-width":319`},
		{`"common.settings.windows-panel-width":800`, `"common.settings.windows-panel-width":801`},
		{`"common.settings.windows-panel-width":800`, `"common.settings.windows-panel-width":440.5`},
		{`"C:\\资料\\设备 O'Connor\\"`, `"C:relative"`},
		{`"C:\\资料\\设备 O'Connor\\"`, `"//team/share/data"`},
		{`"C:\\资料\\设备 O'Connor\\"`, `"\\\\localhost\\pipe\\name"`},
		{`"C:\\资料\\设备 O'Connor\\"`, `"\\\\team\\share\\a\u2028b"`},
		{`"C:\\资料\\设备 O'Connor\\"`, `"\\\\team\\share\\a\u2029b"`},
		{`"C:\\资料\\设备 O'Connor\\"`, `"资料\\NUL.txt"`},
		{`"C:\\资料\\设备 O'Connor\\"`, `"资料\uD800"`},
		{`"  <em>说明是纯文本</em>\r\n📎  "`, `"\uD800"`},
		{`"  <em>说明是纯文本</em>\r\n📎  "`, `"\u0000"`},
		{`"  <em>说明是纯文本</em>\r\n📎  "`, "\"" + strings.Repeat("📎", 1025) + "\""},
	} {
		invalid := strings.Replace(valid, pair[0], pair[1], 1)
		if invalid == valid {
			t.Fatalf("test didn't substitute %q", pair[0])
		}
		request("PUT", putPath, invalid, own, &admin, 400)
	}
	request("PUT", putPath, valid+"{}", own, &admin, 400)
	request("PUT", putPath, strings.Repeat(" ", 32<<10)+valid, own, &admin, 413)
	assertPreset(valid, request("GET", getPath, "", own, &member, 200))
	assertRows(1)
	updated := strings.Replace(valid, `"green"`, `"blue"`, 1)
	assertPreset(updated, request("PUT", putPath, updated, own, &admin, 200))
	body := request("GET", getPath, "", own, &member, 200)
	assertPreset(updated, body)
	assertRows(1)
	t.Logf("T24_PROVIDER_FIXTURE_JSON=%s", body)

	// The authenticated script form defaults do not reuse or modify the ordinary export.
	const getDefaults = "/api/script-interaction-defaults"
	const putDefaults = "/api/admin/script-interaction-defaults"
	const key = "script_interaction_defaults_v1"
	const manual = `{"answerMode":"manual"}`
	const automatic = `{"answerMode":"auto"}`
	const manualLegacy = `{"answerMode":"manual","answerKey":"","exitKey":"","panelMode":"always","panelKey":"","manualAnswerCount":1,"deepThinking":true}`
	const initial = `{"answerMode":"auto","answerKey":"","exitKey":"","panelMode":"always","panelKey":"","manualAnswerCount":1,"deepThinking":true}`
	const input = `{"panelMode":"hold","exitKey":"f24","answerKey":"shift+ctrl+x","answerMode":"manual","panelKey":"Alt+up"}`
	const configured = `{"answerMode":"manual","answerKey":"Ctrl+Shift+X","exitKey":"F24","panelMode":"hold","panelKey":"Alt+ArrowUp","manualAnswerCount":1,"deepThinking":true}`
	const full = `{"answerMode":"manual","answerKey":"Ctrl+Shift+X","exitKey":"F24","panelMode":"hold","panelKey":"Alt+ArrowUp","manualAnswerCount":6,"deepThinking":false}`
	const hidden = `{"answerMode":"auto","answerKey":"","exitKey":"","panelMode":"never","panelKey":"","manualAnswerCount":9007199254740991,"deepThinking":false}`

	saved := entity.UserScript{
		UserID: member.ID, Name: "existing defaults fixture", ShortCode: "defaults-fixture",
		Parameters: `{"common.settings.windows-manual-answer-count":3,"cx.new.study.deepThinking":true}`,
	}
	if err := db.Create(&saved).Error; err != nil {
		t.Fatal(err)
	}
	request("GET", getDefaults, "", own, nil, 401)
	request("PUT", putDefaults, full, own, nil, 401)
	assertPreset(initial, request("GET", getDefaults, "", own, &member, 200))
	request("PUT", putDefaults, full, own, &member, 403)
	request("PUT", putDefaults, full, "cross-site", &admin, 403)
	assertPreset(initial, request("GET", getDefaults, "", own, &member, 200))

	// Existing settings can contain the old raw mode rather than a JSON object.
	if err := db.Create(&entity.SystemSetting{Key: key, Value: "manual"}).Error; err != nil {
		t.Fatal(err)
	}
	assertPreset(manualLegacy, request("GET", getDefaults, "", own, &member, 200))
	if err := db.Model(&entity.SystemSetting{}).Where(map[string]any{"key": key}).Update("value", input).Error; err != nil {
		t.Fatal(err)
	}
	assertPreset(configured, request("GET", getDefaults, "", own, &member, 200))
	assertPreset(configured, request("PUT", putDefaults, input, own, &admin, 200))
	assertPreset(configured, request("GET", getDefaults, "", own, &member, 200))
	assertPreset(full, request("PUT", putDefaults, full, own, &admin, 200))
	assertPreset(full, request("GET", getDefaults, "", own, &member, 200))
	for _, invalid := range []string{
		`{}`, `[]`, `null`, `{"answerMode":null}`, `{"answerMode":true}`,
		`{"answerMode":"MANUAL"}`, `{"answerMode":" manual "}`, `{"AnswerMode":"manual"}`,
		`{"answerMode":"auto","answerMode":"manual"}`, `{"answerMode":"manual","extra":true}`,
		`{"answerMode":"auto","answerKey":"","exitKey":"","panelMode":"always"}`,
		manual + `{}`,
		strings.Replace(configured, `"panelKey":"Alt+ArrowUp"`, `"panelKey":""`, 1),
		strings.Replace(configured, `"panelKey":"Alt+ArrowUp"`, `"panelKey":null`, 1),
		strings.Replace(configured, `"panelKey":"Alt+ArrowUp"`, `"panelKey":["F4"]`, 1),
		strings.Replace(configured, `"panelKey":"Alt+ArrowUp"`, `"panelKey":"shift+ctrl+x"`, 1),
		strings.Replace(configured, `"panelKey":"Alt+ArrowUp"`, `"panelKey":"Alt+F4"`, 1),
		strings.Replace(configured, `"panelKey":"Alt+ArrowUp"`, `"panelKey":"Alt+Space"`, 1),
		strings.Replace(configured, `"panelKey":"Alt+ArrowUp"`, `"panelKey":"Ctrl+Shift+Q"`, 1),
		strings.Replace(configured, `"panelKey":"Alt+ArrowUp"`, `"panelKey":"Ctrl+Alt+Shift+Q"`, 1),
		strings.Replace(configured, `"panelKey":"Alt+ArrowUp"`, `"panelKey":"Alt+Alt+Up"`, 1),
		strings.Replace(configured, `"panelKey":"Alt+ArrowUp"`, `"panelKey":"Alt"`, 1),
		strings.Replace(configured, `"panelKey":"Alt+ArrowUp"`, `"panelKey":"F25"`, 1),
		strings.Replace(configured, `"hold"`, `"sometimes"`, 1),
		strings.Replace(configured, `"exitKey":"F24"`, `"exitKey":"Ctrl+Shift+W"`, 1),
		strings.Replace(configured, `"exitKey":"F24"`, `"exitKey":"Ctrl+Shift+Q"`, 1),
		strings.Replace(configured, `"exitKey":"F24"`, `"exitKey":"Alt+ArrowUp"`, 1),
		strings.Replace(configured, `"answerKey":"Ctrl+Shift+X"`, `"answerKey":"Ctrl+Shift+Q"`, 1),
		strings.Replace(configured, `"answerKey":"Ctrl+Shift+X"`, `"answerKey":""`, 1),
		strings.Replace(full, `,"manualAnswerCount":6`, "", 1),
		strings.Replace(full, `,"deepThinking":false`, "", 1),
		strings.Replace(full, `"manualAnswerCount":6`, `"manualAnswerCount":6,"manualAnswerCount":1`, 1),
		strings.Replace(full, `"deepThinking":false`, `"deepThinking":false,"deepThinking":true`, 1),
		strings.Replace(full, `"manualAnswerCount":6`, `"ManualAnswerCount":6`, 1),
		strings.Replace(full, `"deepThinking":false`, `"DeepThinking":false`, 1),
		strings.Replace(full, `"manualAnswerCount":6`, `"manualAnswerCount":0`, 1),
		strings.Replace(full, `"manualAnswerCount":6`, `"manualAnswerCount":-1`, 1),
		strings.Replace(full, `"manualAnswerCount":6`, `"manualAnswerCount":6.0`, 1),
		strings.Replace(full, `"manualAnswerCount":6`, `"manualAnswerCount":6e0`, 1),
		strings.Replace(full, `"manualAnswerCount":6`, `"manualAnswerCount":9007199254740992`, 1),
		strings.Replace(full, `"manualAnswerCount":6`, `"manualAnswerCount":"6"`, 1),
		strings.Replace(full, `"manualAnswerCount":6`, `"manualAnswerCount":null`, 1),
		strings.Replace(full, `"deepThinking":false`, `"deepThinking":"false"`, 1),
		strings.Replace(full, `"deepThinking":false`, `"deepThinking":null`, 1),
	} {
		request("PUT", putDefaults, invalid, own, &admin, 400)
	}
	request("PUT", putDefaults, strings.Repeat(" ", 8192)+manual, own, &admin, 413)
	assertPreset(full, request("GET", getDefaults, "", own, &member, 200))
	assertPreset(updated, request("GET", getPath, "", own, &member, 200))
	assertPreset(hidden, request("PUT", putDefaults, hidden, own, &admin, 200))
	assertPreset(hidden, request("GET", getDefaults, "", own, &member, 200))
	assertPreset(manualLegacy, request("PUT", putDefaults, manual, own, &admin, 200))
	assertPreset(initial, request("PUT", putDefaults, automatic, own, &admin, 200))
	assertPreset(initial, request("GET", getDefaults, "", own, &member, 200))
	var legacySetting entity.SystemSetting
	if err := db.Where(map[string]any{"key": key}).Take(&legacySetting).Error; err != nil || legacySetting.Value != "auto" {
		t.Fatalf("mode-only PUT no longer writes a plain mode: %q (%v)", legacySetting.Value, err)
	}
	var count int64
	if err := db.Model(&entity.SystemSetting{}).Where(map[string]any{"key": key}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("expected a single independent default setting, got %d (%v)", count, err)
	}
	var stillSaved entity.UserScript
	if err := db.First(&stillSaved, saved.ID).Error; err != nil || stillSaved.Parameters != saved.Parameters || !stillSaved.UpdatedAt.Equal(saved.UpdatedAt) {
		t.Fatalf("new-script defaults rewrote an existing script: parameters=%s err=%v", stillSaved.Parameters, err)
	}

	// Expanded presets use the existing permissions and storage, without filling
	// in preferences the editor did not explicitly override.
	{
		const oldSchema = `"ordinary-native-options/v1"`
		const newSchema = `"ordinary-native-options/v2"`
		base := strings.Replace(updated, oldSchema, newSchema, 1)
		withSettings := func(payload, fields string) string {
			return strings.Replace(payload, `"settings":{`, `"settings":{`+fields+`,`, 1)
		}
		full := withSettings(base, `"common.settings.extension-enabled":false,`+
			`"common.settings.windows-answer-threads":1,`+
			`"cx.new.study.enableAnswer":false,`+
			`"cx.new.study.enableAIFallbackAnswer":false,`+
			`"cx.new.study.useAsyncTikuSearch":false,`+
			`"cx.new.study.aiFallbackFailureAction":"skip",`+
			`"cx.new.study.enableLocalQuestionCache":false`)
		request("PUT", putPath, full, own, nil, 401)
		request("PUT", putPath, full, own, &member, 403)
		request("PUT", putPath, full, "cross-site", &admin, 403)
		assertPreset(updated, request("GET", getPath, "", own, &member, 200))
		assertPreset(full, request("PUT", putPath, full, own, &admin, 200))
		assertPreset(full, request("GET", getPath, "", own, &member, 200))
		assertRows(1)

		for _, invalid := range []string{
			base, // v2 requires at least one explicitly supplied preference.
			strings.Replace(full, newSchema, oldSchema, 1), // v1 is the original exact shape.
			withSettings(base, `"common.settings.tiku-adapter.key":"fixture-secret"`),
			withSettings(base, `"cx.new.study.unknown":true`),
			withSettings(base, `"cx.new.study.enableAnswer":false,"cx.new.study.enableAnswer":true`),
			withSettings(base, `"cx.new.study.enableAnswer":null`),
			withSettings(base, `"common.settings.extension-enabled":"false"`),
			withSettings(base, `"common.settings.windows-answer-threads":0`),
			withSettings(base, `"common.settings.windows-answer-threads":5`),
			withSettings(base, `"common.settings.windows-answer-threads":2.0`),
			withSettings(base, `"common.settings.windows-answer-threads":2e0`),
			withSettings(base, `"cx.new.study.aiFallbackFailureAction":"other"`),
			withSettings(strings.Replace(base, `"common.settings.windows-panel-theme":"blue"`, `"wrong-panel-theme":"blue"`, 1),
				`"cx.new.study.enableLocalQuestionCache":false`),
		} {
			request("PUT", putPath, invalid, own, &admin, 400)
		}
		assertPreset(full, request("GET", getPath, "", own, &member, 200))

		sparse := withSettings(base, `"common.settings.windows-answer-threads":4`)
		assertPreset(sparse, request("PUT", putPath, sparse, own, &admin, 200))
		assertPreset(sparse, request("GET", getPath, "", own, &member, 200))
		assertPreset(updated, request("PUT", putPath, updated, own, &admin, 200))
		assertPreset(updated, request("GET", getPath, "", own, &member, 200))
		assertRows(1)
	}
}
