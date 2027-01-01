package api

import (
	"context"
	"embed"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
)

// TestScriptCrashWeakNetworkImmediateRestart 验证「发生闪退 → 用户立刻重跑脚本 →
// 刚好处于弱网环境」全链路端到端行为，覆盖三种真实场景：
//  1. 闪退瞬间发 UDP CXEND1 快速释放，同时旧进程在弱网下慢速上传崩溃封口日志（不阻塞重启）；
//  2. UDP 被防火墙/CDN 丢弃且旧进程 HTTPS /end 在弱网延迟 1.5s，新启动器在 409 SCRIPT_DEVICE_BUSY
//     上按 HTA/PowerShell 退避策略自动重试并无缝启动，零滞留兑换令牌；
//  3. 进程被强杀/完全断网（UDP 与 HTTPS /end 均未到达），服务端 1 分钟心跳超时兜底释放槽位。
func TestScriptCrashWeakNetworkImmediateRestart(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	mgr, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mgr.CloseManager(); err != nil {
			t.Error(err)
		}
	})
	db := mgr.GetDB()
	const host = "crash-weak-restart.invalid"
	if err := service.ConfigureSiteHosts([]string{host}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })

	gin.SetMode(gin.TestMode)
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	SetWebRouter(embed.FS{}, nil, router)

	// 启动真实回环 UDP 快速释放监听
	udpCtx, udpCancel := context.WithCancel(context.Background())
	udpDone, udpPort, err := service.StartScriptLeaseEndUDPListener(udpCtx, db, "127.0.0.1:0", -1)
	if err != nil {
		t.Fatalf("start UDP listener: %v", err)
	}
	t.Cleanup(func() {
		udpCancel()
		<-udpDone
	})

	// 准备托管脚本（无次数上限）
	owner := entity.User{Username: "weak-restart-owner", Role: "user", Status: "enabled", Balance: 500}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	admin := entity.User{ID: 1, Role: "admin"}
	version, err := service.UploadScriptVersionWithDB(db, admin, "weak-restart-v1", "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
		Name: "crash-weak-restart", VersionID: version.ID, BaseDomain: host,
		BillingMode: entity.ScriptBillingModeEscrow, SkipOwnerBindingCheck: true,
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: host, HTTPS: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	entryURL, err := url.Parse(item.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	// 开启全局诊断日志收集，以便验证崩溃封口日志落盘
	if err := db.AutoMigrate(&entity.ClientRunLog{}, &entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}

	postEntryV2 := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, entryURL.String(), nil)
		req.RemoteAddr = "127.0.0.1:4555"
		req.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
		req.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	exchangeAndActivate := func(t *testing.T, exchangeURL, exchangeToken, identity string) service.ScriptRunSessionGrant {
		t.Helper()
		exReq := httptest.NewRequest(http.MethodPost, exchangeURL, strings.NewReader(`{}`))
		exReq.RemoteAddr = "127.0.0.1:4555"
		exReq.Header.Set("Content-Type", "application/json")
		exReq.Header.Set("X-Script-Token", exchangeToken)
		exReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		exRec := httptest.NewRecorder()
		router.ServeHTTP(exRec, exReq)
		if exRec.Code != http.StatusOK {
			t.Fatalf("exchange-bootstrap-v2 HTTP %d: %s", exRec.Code, exRec.Body.String())
		}
		var manifest struct {
			ActivationToken string `json:"activationToken"`
		}
		if err := json.Unmarshal(exRec.Body.Bytes(), &manifest); err != nil || manifest.ActivationToken == "" {
			t.Fatalf("invalid exchange manifest: %s (%v)", exRec.Body.String(), err)
		}
		actReq := httptest.NewRequest(http.MethodPost, "https://"+host+"/api/script-command/"+item.ShortCode+"/activate", nil)
		actReq.RemoteAddr = "127.0.0.1:4555"
		actReq.Header.Set("X-Script-Activation", manifest.ActivationToken)
		actReq.Header.Set("X-Script-Identity", identity)
		actRec := httptest.NewRecorder()
		router.ServeHTTP(actRec, actReq)
		if actRec.Code != http.StatusOK {
			t.Fatalf("activate HTTP %d: %s", actRec.Code, actRec.Body.String())
		}
		var grant service.ScriptRunSessionGrant
		if err := json.Unmarshal(actRec.Body.Bytes(), &grant); err != nil || grant.Token == "" {
			t.Fatalf("invalid activate response: %s (%v)", actRec.Body.String(), err)
		}
		return grant
	}
	startFreshLease := func(t *testing.T, identity string) service.ScriptRunSessionGrant {
		t.Helper()
		w := postEntryV2()
		if w.Code != http.StatusOK {
			t.Fatalf("POST entry HTTP %d: %s", w.Code, w.Body.String())
		}
		var boot struct {
			ExchangeURL string `json:"exchangeUrl"`
			Token       string `json:"token"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &boot); err != nil || boot.Token == "" {
			t.Fatalf("invalid entry JSON: %s (%v)", w.Body.String(), err)
		}
		return exchangeAndActivate(t, boot.ExchangeURL, boot.Token, identity)
	}
	uploadFinalCrashLog := func(token, identity, text string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]any{
			"version": "6.4.0", "text": text, "truncated": false, "in_progress": false,
		})
		req := httptest.NewRequest(http.MethodPost, "https://"+host+"/api/extension-logs/script-run-log", strings.NewReader(string(payload)))
		req.RemoteAddr = "127.0.0.1:4555"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Script-Identity", identity)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	// 验证旧版 HTA / PowerShell 入口已返回 410 Gone，而 v2 协议入口返回 JSON 发现元数据
	t.Run("LegacyLaunchersRetiredAndV2EntryDiscovery", func(t *testing.T) {
		htaReq := httptest.NewRequest(http.MethodGet, entryURL.String(), nil)
		htaReq.Header.Set("User-Agent", "Mozilla/4.0 (compatible; MSIE 7.0; Windows NT 10.0; Trident/7.0)")
		htaRec := httptest.NewRecorder()
		router.ServeHTTP(htaRec, htaReq)
		if htaRec.Code != http.StatusGone || !strings.Contains(htaRec.Body.String(), "SCRIPT_LEGACY_PROTOCOL_DISABLED") {
			t.Fatalf("legacy HTA entry must return 410 Gone, got HTTP %d: %s", htaRec.Code, htaRec.Body.String())
		}
		psReq := httptest.NewRequest(http.MethodGet, entryURL.String(), nil)
		psReq.Header.Set("User-Agent", "WindowsPowerShell/5.1")
		psRec := httptest.NewRecorder()
		router.ServeHTTP(psRec, psReq)
		if psRec.Code != http.StatusGone || !strings.Contains(psRec.Body.String(), "SCRIPT_LEGACY_PROTOCOL_DISABLED") {
			t.Fatalf("legacy PowerShell entry must return 410 Gone, got HTTP %d: %s", psRec.Code, psRec.Body.String())
		}
		v2Req := httptest.NewRequest(http.MethodGet, entryURL.String(), nil)
		v2Req.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		v2Rec := httptest.NewRecorder()
		router.ServeHTTP(v2Rec, v2Req)
		if v2Rec.Code != http.StatusOK || !strings.Contains(v2Rec.Body.String(), `"protocol":2`) {
			t.Fatalf("v2 entry discovery failed: HTTP %d: %s", v2Rec.Code, v2Rec.Body.String())
		}
	})

	// 场景 1：客户端闪退 → UDP CXEND1 立即释放槽位 → 同时旧客户端在弱网下慢传崩溃日志（延迟 1.2s）→
	// 用户 50ms 后立刻重跑脚本 → 首次即成功激活新租约，且旧客户端 1.2s 后封口崩溃日志依然成功落盘。
	t.Run("CrashUDPFastReleaseWhileSlowFinalLogUploadsOnWeakNetwork", func(t *testing.T) {
		idA, idB := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
		leaseA := startFreshLease(t, idA)
		if leaseA.EndUDPPort != udpPort {
			t.Fatalf("expected endUdpPort=%d, got %d", udpPort, leaseA.EndUDPPort)
		}

		// 模拟客户端闪退：先发 UDP CXEND1 快速销毁包
		conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: udpPort})
		if err != nil {
			t.Fatal(err)
		}
		pkt := service.BuildScriptLeaseEndUDPPacket(item.ShortCode, leaseA.Token, idA, time.Now())
		if _, err := conn.Write([]byte(pkt)); err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()

		// 模拟弱网：旧客户端的最终崩溃日志在 1.2s 后才到达服务端
		var logWg sync.WaitGroup
		var delayedLogStatus int
		logWg.Add(1)
		go func() {
			defer logWg.Done()
			time.Sleep(1200 * time.Millisecond)
			rec := uploadFinalCrashLog(leaseA.Token, idA,
				"2026-12-31T14:00:00.000Z [错误] [进程崩溃] 退出归因=第三方考试客户端自行异常闪退/崩溃导致整体退出，主进程退出码=0xC0000005\n")
			delayedLogStatus = rec.Code
		}()

		// 等 UDP 落地（通常 <20ms，上限 1s），确保仍在 1.2s 慢日志完成之前立刻重跑
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			busy, _ := service.ScriptHasActiveLeaseWithDB(db, item.ID)
			if !busy {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		// 用户立刻重新运行脚本：必须首轮即成功，零 409 拦截
		leaseB := startFreshLease(t, idB)
		if leaseB.Token == leaseA.Token {
			t.Fatal("expected distinct replacement lease after crash")
		}

		// 等待弱网延迟的崩溃封口日志完成：仍应返回 204（60s 宽限期）且不干扰新会话 B
		logWg.Wait()
		if delayedLogStatus != http.StatusNoContent {
			t.Fatalf("delayed weak-network final crash log returned HTTP %d, want 204", delayedLogStatus)
		}
		if _, err := service.HeartbeatScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+leaseB.Token, idB, "127.0.0.1"); err != nil {
			t.Fatalf("new leaseB must remain healthy after old crash log sealed: %v", err)
		}

		// 收尾释放 leaseB 供下一子场景使用
		if err := service.EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+leaseB.Token, idB, "127.0.0.1", host); err != nil {
			t.Fatalf("end leaseB: %v", err)
		}
	})

	// 场景 2：UDP 被防火墙/CDN 丢弃 + 弱网下旧进程 HTTPS /end 延迟 1.4s →
	// 用户 50ms 后立刻重跑脚本 → 第 1 次撞 409 SCRIPT_DEVICE_BUSY（零滞留兑换令牌）→
	// 启动器按 1.2s 退避重试 → 等旧进程慢速 /end 落地后自动成功激活新租约，零报错。
	t.Run("CrashUDPBlockedWeakNetworkSlowHTTPSEndWithImmediateRestartBackoff", func(t *testing.T) {
		idA, idB := strings.Repeat("c3", 32), strings.Repeat("d4", 32)
		leaseA := startFreshLease(t, idA)

		var endWg sync.WaitGroup
		endWg.Add(1)
		go func() {
			defer endWg.Done()
			// 模拟弱网：UDP 丢包，HTTPS POST /end 耗时 1.4 秒才到达服务端
			time.Sleep(1400 * time.Millisecond)
			req := httptest.NewRequest(http.MethodPost, "https://"+host+"/api/script-command/"+item.ShortCode+"/end", nil)
			req.RemoteAddr = "127.0.0.1:4555"
			req.Header.Set("Authorization", "Bearer "+leaseA.Token)
			req.Header.Set("X-Script-Identity", idA)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != http.StatusNoContent {
				t.Errorf("slow HTTPS /end HTTP %d, want 204", w.Code)
			}
		}()

		time.Sleep(50 * time.Millisecond)
		// 模拟 HTA / PowerShell 启动器：遇到 409 SCRIPT_DEVICE_BUSY 最多退避重试 3 次（每次 1.2s）
		var startRec *httptest.ResponseRecorder
		busyHits := 0
		for attempt := 0; attempt < 4; attempt++ {
			startRec = postEntryV2()
			if startRec.Code == http.StatusConflict && strings.Contains(startRec.Body.String(), "SCRIPT_DEVICE_BUSY") {
				busyHits++
				// 409 拦截绝不能滞留未使用的兑换令牌
				var stranded int64
				if err := db.Model(&entity.ScriptExchangeToken{}).
					Where("script_id = ? AND purpose = ? AND used_at IS NULL", item.ID, "exchange").
					Count(&stranded).Error; err != nil || stranded != 0 {
					t.Fatalf("busy 409 stranded unused exchange tokens: count=%d err=%v", stranded, err)
				}
				if attempt < 3 {
					time.Sleep(1200 * time.Millisecond)
					continue
				}
			}
			break
		}
		endWg.Wait()
		if busyHits == 0 {
			t.Fatal("expected initial weak-network race to hit 409 SCRIPT_DEVICE_BUSY before slow /end landed")
		}
		if startRec.Code != http.StatusOK {
			t.Fatalf("immediate restart after weak-network backoff failed with HTTP %d: %s", startRec.Code, startRec.Body.String())
		}
		var boot struct {
			ExchangeURL string `json:"exchangeUrl"`
			Token       string `json:"token"`
		}
		if err := json.Unmarshal(startRec.Body.Bytes(), &boot); err != nil || boot.Token == "" {
			t.Fatalf("invalid boot JSON after retry: %s (%v)", startRec.Body.String(), err)
		}
		leaseB := exchangeAndActivate(t, boot.ExchangeURL, boot.Token, idB)

		// 旧客户端随后补传的崩溃封口日志仍成功落盘
		if rec := uploadFinalCrashLog(leaseA.Token, idA, "2026-12-31T14:01:00.000Z [错误] [进程崩溃] 弱网补传封口日志\n"); rec.Code != http.StatusNoContent {
			t.Fatalf("post-slow-end crash log returned HTTP %d, want 204", rec.Code)
		}
		if err := service.EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+leaseB.Token, idB, "127.0.0.1", host); err != nil {
			t.Fatalf("end leaseB: %v", err)
		}
	})

	// 场景 3：强杀/完全断网（UDP 与 HTTPS /end 均未到达）→ 59s 仍保护，61s 超过 1 分钟自动释放
	t.Run("HardKillBlackoutOneMinuteHeartbeatTimeoutFallback", func(t *testing.T) {
		idA, idB := strings.Repeat("e5", 32), strings.Repeat("f6", 32)
		leaseA := startFreshLease(t, idA)

		// 拨到 59 秒前：尚未超过 1 分钟断网阈值，仍拦截并发启动
		justBefore := time.Now().Add(-59 * time.Second)
		if err := db.Model(&entity.ScriptRunSession{}).Where("token_hash = ?", service.HashForTest(leaseA.Token)).
			Update("last_heartbeat_at", justBefore).Error; err != nil {
			t.Fatal(err)
		}
		if w := postEntryV2(); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "SCRIPT_DEVICE_BUSY") {
			t.Fatalf("at 59s expected 409 SCRIPT_DEVICE_BUSY, got HTTP %d: %s", w.Code, w.Body.String())
		}

		// 拨到 61 秒前：超过 1 分钟心跳超时，重启立即接管槽位
		pastOneMin := time.Now().Add(-61 * time.Second)
		if err := db.Model(&entity.ScriptRunSession{}).Where("token_hash = ?", service.HashForTest(leaseA.Token)).
			Update("last_heartbeat_at", pastOneMin).Error; err != nil {
			t.Fatal(err)
		}
		leaseB := startFreshLease(t, idB)
		if leaseB.Token == leaseA.Token {
			t.Fatal("expected fresh leaseB after 1-minute blackout timeout")
		}
		var revoked entity.ScriptRunSession
		if err := db.Where("token_hash = ?", service.HashForTest(leaseA.Token)).First(&revoked).Error; err != nil ||
			revoked.RevokedAt == nil || revoked.RevokedReason != entity.ScriptRevokeReasonHeartbeatTimeout {
			t.Fatalf("old leaseA not revoked with heartbeat_timeout: %+v err=%v", revoked, err)
		}
		if err := service.EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+leaseB.Token, idB, "127.0.0.1", host); err != nil {
			t.Fatalf("end leaseB: %v", err)
		}
	})
}
