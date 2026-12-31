package controller

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/itihey/tikuAdapter/internal/dao"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

const authCookieName = "tiku_token"

var sendPublicSMSCodeWithDB = func(input service.SendSMSCodeInput) error {
	return service.SendSMSCodeWithDB(dao.User.UnderlyingDB(), input)
}

var sendUserPhoneChangeSMSCodeWithDB = func(input service.SendSMSCodeInput) error {
	return service.SendSMSCodeWithDB(dao.User.UnderlyingDB(), input)
}

var updateUserPhoneWithVerificationWithDB = func(userID int32, phone string, smsCode string) (entity.User, error) {
	return service.UpdateUserPhoneWithVerificationWithDB(dao.User.UnderlyingDB(), userID, phone, smsCode)
}

var bindCurrentUserWechatWithDB = func(bindToken string, userID int32) (entity.User, error) {
	return service.BindWechatToUserWithDB(dao.User.UnderlyingDB(), nil, bindToken, userID)
}

var bindCurrentUserWechatByCodeWithDB = func(input service.WechatCodeBindInput) (entity.User, error) {
	return service.BindWechatCodeToUserWithDB(dao.User.UnderlyingDB(), input.Client, input.Code, input.UserID)
}

var unbindCurrentUserWechatWithDB = func(userID int32) (entity.User, error) {
	return service.UnbindWechatFromUserWithDB(dao.User.UnderlyingDB(), userID)
}

var verifySMSCodeWithDB = func(phone string, scene string, smsCode string) (service.SMSVerificationEvidence, error) {
	return service.VerifySMSCodeDetailedWithDB(dao.User.UnderlyingDB(), phone, scene, smsCode)
}

var consumeCaptchaTokenWithDB = func(token string, scene string, requestIP string) error {
	return service.ConsumeCaptchaTokenWithDB(dao.User.UnderlyingDB(), token, scene, requestIP)
}

var consumeRegisterCaptchaTokenInTx = func(tx *gorm.DB, token string, scene string, requestIP string) error {
	return service.ConsumeCaptchaTokenInTx(tx, token, scene, requestIP)
}

var verifyRegisterSMSCodeInTx = func(tx *gorm.DB, phone string, scene string, smsCode string) (service.SMSVerificationEvidence, error) {
	return service.VerifySMSCodeDetailedInTx(tx, phone, scene, smsCode)
}

// isUserEnabled 是**访问判据的原语义**：只有显式 enabled、或空串（历史行）。
//
// ⚠️ 它回答「这个账号是不是正常状态」，**不是**「能不能持有会话」，
// 也**不是**「能不能消费」—— 那两件事各有自己的判据：
//   - 会话可否存在   → isUserSessionAllowed（多认 closure_pending）
//   - 消费准入       → isUserSpendable（严格 enabled，钱的路上一律从严）
//
// 一个布尔承载三种意图，是这类权限 bug 的常见来源：把 closure_pending 塞进这里
// 会让「可消费」和「可登录」同时被放开。
func isUserEnabled(user *entity.User) bool {
	if user == nil {
		return false
	}
	status := strings.TrimSpace(user.Status)
	return status == "" || strings.EqualFold(status, "enabled")
}

// isUserSessionAllowed 是**会话判据**：允许持有会话、允许重新登录。
//
// 比 isUserEnabled 多认 closure_pending —— task_doc/76 §3.3.3 要求注销等待期内
// 「可以登录、必须能撤销注销」。若会话判据只认 enabled，用户申请完注销，
// 下一个请求就会被 401「用户已被禁用」踢出去，撤销入口根本点不到（误点无救）。
//
// ⚠️ 它**不**代表可消费：等待期内消费由 isUserSpendable 拦（见该函数注释）。
// 调用点必须限定在「会话是否存在」这一件事上：Auth、optionalLogoutUser、
// UserLogin、UserSMSLogin。不要在收费/扣费路径上用它。
//
// isUserClosurePending 定义在 closure.go（与本文件同包）。
func isUserSessionAllowed(user *entity.User) bool {
	if user == nil {
		return false
	}
	return isUserEnabled(user) || isUserClosurePending(user)
}

// isUserSpendable 是**消费准入**判据：必须显式 enabled，空串不算。
//
// 沿用计费路径既有口径（spending_budget.go / ai_fallback.go / search.go 的扣费前
// 复核都是 `status == "enabled"`）：钱的路上一律从严，不引入「空串也算正常」
// 这种在 isUserEnabled 里成立、但在扣费时不该成立的历史兼容。
//
// 注销等待期（closure_pending）在这里被拒 ⇒ 与 task_doc/76 §3.3.3「等待期内不可消费」一致。
func isUserSpendable(user *entity.User) bool {
	return user != nil && strings.EqualFold(strings.TrimSpace(user.Status), "enabled")
}

func isAdminUser(user *entity.User) bool {
	return user != nil && strings.EqualFold(strings.TrimSpace(user.Role), "admin")
}

func normalizeUserRole(role string) string {
	if strings.EqualFold(strings.TrimSpace(role), "admin") {
		return "admin"
	}
	return "user"
}

// normalizeUserStatus 归一化账号状态。
//
// 合法取值**只有下面全部 4 个**，其它任何输入（含拼错、未知值）都落回 enabled：
//
//	enabled          正常
//	disabled         已禁用
//	closure_pending  已申请注销，等待期（task_doc/76 §3.3.2）
//	banned           已封禁
//
// ⚠️ **新增状态必须同步登记在此，否则会被改回 enabled（静默失效）。**
// 这个坑已经踩了两次，两次的症状完全一样：界面提示操作成功、实际没生效、且不报错。
//
//  1. closure_pending（task_doc/76 §3.3.2 红线 4）—— 用户点完注销申请，
//     状态被静默改回 enabled，等待期根本没生效。
//  2. banned —— 管理员点「封禁」，状态被静默改回 enabled，**实际没封**。
//     封禁是风控动作，静默失败比报错严重得多：运营以为已拦住，其实对方照常使用。
//
// 两个写路径都经过本函数，漏登记就是漏改全部入口：
//
//	CreateUser（user.go）—— 创建用户时归一化入参
//	UpdateUser（user.go）—— 管理员手动改状态的**唯一**入口
//
// 对应回归：closure_test.go 的 TestClosurePendingStatusSurvivesAdminProfileUpdate、
// user_status_banned_test.go 的 TestBannedStatusSurvivesAdminProfileUpdate。
// 两者都是「把这个状态从白名单删掉就会变红」的尺子。
func normalizeUserStatus(status string) string {
	switch {
	case strings.EqualFold(strings.TrimSpace(status), "disabled"):
		return "disabled"
	case strings.EqualFold(strings.TrimSpace(status), userStatusClosurePending):
		return userStatusClosurePending
	case strings.EqualFold(strings.TrimSpace(status), userStatusBanned):
		return userStatusBanned
	default:
		return "enabled"
	}
}

func validatePasswordComplexity(password string) error {
	trimmed := strings.TrimSpace(password)
	if trimmed == "" {
		return fmt.Errorf("密码不能为空")
	}
	if err := validateBcryptPasswordLength(trimmed); err != nil {
		return err
	}
	if len([]rune(trimmed)) < 8 {
		return fmt.Errorf("密码至少需要 8 位，且需包含大小写字母、数字和特殊字符")
	}

	hasUpper := false
	hasLower := false
	hasDigit := false
	hasSpecial := false
	for _, ch := range trimmed {
		switch {
		case ch >= 'A' && ch <= 'Z':
			hasUpper = true
		case ch >= 'a' && ch <= 'z':
			hasLower = true
		case ch >= '0' && ch <= '9':
			hasDigit = true
		default:
			hasSpecial = true
		}
	}
	if !hasUpper || !hasLower || !hasDigit || !hasSpecial {
		return fmt.Errorf("密码至少需要 8 位，且需包含大小写字母、数字和特殊字符")
	}
	return nil
}

func validateAdminManagedPassword(password string) error {
	trimmed := strings.TrimSpace(password)
	if trimmed == "" {
		return fmt.Errorf("密码不能为空")
	}
	return validateBcryptPasswordLength(trimmed)
}

func validateBcryptPasswordLength(password string) error {
	if err := util.ValidateBcryptPasswordBytes(password); err != nil {
		return fmt.Errorf("密码不能超过 %d 字节", util.BcryptMaxPasswordBytes)
	}
	return nil
}

// Auth 鉴权
func Auth(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	// 兼容 `Bearer <jwt>` 与裸 token（2026-11-18）。
	//
	// ⚠️ 剥离**只作用于 Authorization 头**，不作用于 Cookie：
	// setAuthCookie 写入的本来就是裸 token，对 cookie 值做剥离会让
	// 「token 恰好以 Bearer 开头」的极端情况被误处理，而那是无意义的风险。
	tokenValue := stripBearerTokenPrefix(c.Request.Header.Get("Authorization"))
	cookieCredential := false
	if tokenValue == "" {
		cookieValue, err := c.Cookie(authCookieName)
		if err == nil {
			tokenValue = strings.TrimSpace(cookieValue)
			cookieCredential = tokenValue != ""
		}
	}
	claims, err := util.ParseJwtWithClaims(tokenValue)

	if err != nil {
		logger.SysLog(err.Error())
		c.AbortWithStatusJSON(401, gin.H{
			"message": "请重新登录",
		})
		return
	}

	subject, err := claims.GetSubject()
	if err != nil {
		logger.SysLog(err.Error())
		c.AbortWithStatusJSON(401, gin.H{
			"message": "请重新登录",
		})
		return
	}

	userID, err := strconv.Atoi(subject)
	if err != nil || userID <= 0 {
		c.AbortWithStatusJSON(401, gin.H{"message": "请重新登录"})
		return
	}

	user, err := dao.User.Where(dao.User.ID.Eq(int32(userID))).First()
	if err != nil {
		logger.SysLog(err.Error())
		c.AbortWithStatusJSON(401, gin.H{
			"message": "请重新登录",
		})
		return
	}
	if err := refreshSessionBan(user); err != nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"message": "账号状态暂时无法确认，请稍后重试"})
		return
	}
	if !isUserAppealSessionAllowed(user) {
		c.AbortWithStatusJSON(401, gin.H{
			"message": "用户已被禁用",
		})
		return
	}
	if !tokenCredentialVersionMatches(claims, user.Password) {
		c.AbortWithStatusJSON(401, gin.H{"message": "请重新登录"})
		return
	}
	if !tokenLoginSessionMatches(claims, user.LoginSessionID) {
		c.AbortWithStatusJSON(401, gin.H{"message": "账号已在其他设备登录，请重新登录"})
		return
	}
	if cookieCredential && !cookieRequestContextAllowed(c) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"message": "不支持跨源或跨站 Cookie 请求"})
		return
	}
	if strings.EqualFold(user.Status, "banned") {
		c.Set("account_banned", true)
		if !bannedSessionRouteAllowed(c) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "ACCOUNT_BANNED", "message": "账号已被封禁，仅可查看封禁提示和提交工单申诉"})
			return
		}
		// Appeal access never inherits administrator permissions, even if the
		// banned account used to be an administrator.
		user.Role = "user"
	}
	// 滑动续期（2026-11-19）：所有校验通过后，若这枚令牌已走过半程，就重发一次。
	//
	// 为什么需要：JWTTTL 是 24 小时且没有 refresh 接口，用户正常每天使用也会在
	// 登录满 24 小时的那一刻被踢回登录页 —— 表现为「莫名其妙掉登录」，而真实
	// 原因是自然过期（很多人会误以为是重启导致的，因为重启往往发生在隔天）。
	//
	// 续期条件用「剩余寿命不足一半」而不是「每次都续」：
	//   · 每次都续等于给每个请求都写一次 Set-Cookie，浪费带宽且会让令牌
	//     在日志里高频变化，难以排查；
	//   · 过半才续，最坏情况下用户只要每 12 小时用一次就永不掉线。
	//
	// 只在 cookie 凭证下续期：Authorization 头的调用方（脚本/CLI）自己管理
	// 令牌生命周期，服务端不该替它们改写行为。
	// 同时要求 sid 匹配已在上面的 tokenLoginSessionMatches 里校验过，
	// 所以续出来的新令牌仍绑定同一登录会话，不会绕过单设备登录。
	if cookieCredential && c.FullPath() != ticketAppealVerificationPath {
		if refreshed := util.RefreshJwtIfNeeded(tokenValue, user.ID, user.Password, user.LoginSessionID); refreshed != "" {
			setAuthCookie(c, refreshed)
		}
	}

	// Login/session discovery and the agreement itself must remain usable
	// while the application is waiting for a fresh account receipt.
	path := c.FullPath()
	sessionRead := c.Request.Method == http.MethodGet && (path == "/api/user/info" || path == "/api/user/session" || path == AdminSessionPath)
	accountConsent := (path == WebAgreementAccountPath || path == AdminWebAgreementPath) && c.Query("scope") == ""
	// Ending the current session cannot require accepting a new agreement.
	// The dedicated route still checks the cookie origin, session and admin role.
	adminLogout := path == AdminLogoutPath && c.Request.Method == http.MethodPost
	if !c.GetBool("account_banned") && !sessionRead && !accountConsent && !adminLogout {
		current, err := service.WebAgreementCurrent(dao.User.UnderlyingDB(), user.ID)
		if err != nil {
			c.AbortWithStatusJSON(503, gin.H{"code": "agreement_unavailable"})
			return
		}
		if !current {
			c.AbortWithStatusJSON(403, gin.H{"code": "agreement_required", "clientKind": service.AgreementWebUI})
			return
		}
	}
	c.Set("user", user)
	c.Next()
}

// AuthOrAccessToken accepts the access tokens used by browser integrations, while
// preserving the existing login-JWT behavior for other protected endpoints.
func AuthOrAccessToken(c *gin.Context) {
	authorization := strings.TrimSpace(c.Request.Header.Get("Authorization"))
	if identity := strings.TrimSpace(c.Request.Header.Get("X-Script-Identity")); identity != "" {
		authCtx, session, err := service.ResolveSearchTokenWithScriptIdentity(dao.User.UnderlyingDB(), authorization, identity, c.ClientIP())
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"message": "脚本运行会话无效或已过期"})
			return
		}
		user := authCtx.User
		c.Set("user", &user)
		c.Set("access_token", &authCtx.AccessToken)
		c.Set("script_session", session)
		c.Next()
		return
	}
	if authorization != "" {
		authCtx, err := service.ResolveAccessTokenFromBasicAuth(dao.User.UnderlyingDB(), authorization)
		if err == nil {
			user := authCtx.User
			if c.FullPath() != "/api/user/device-sessions" && !middleware.ClientAgreement(c, dao.User.UnderlyingDB(), user.ID, c.GetHeader(middleware.DeviceIDHeader)) {
				return
			}
			c.Set("user", &user)
			c.Set("access_token", &authCtx.AccessToken)
			c.Next()
			return
		}
	}

	Auth(c)
}

// AuthAccessToken requires a valid access token and never falls back to login JWTs or cookies.
func AuthAccessToken(c *gin.Context) {
	authorization := strings.TrimSpace(c.Request.Header.Get("Authorization"))
	if authorization == "" {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"message": "请提供有效访问令牌"})
		return
	}

	authCtx, session, err := service.ResolveSearchTokenWithScriptIdentity(dao.User.UnderlyingDB(), authorization, c.Request.Header.Get("X-Script-Identity"), c.ClientIP())
	if err != nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"message": "请提供有效访问令牌"})
		return
	}

	user := authCtx.User
	c.Set("user", &user)
	c.Set("access_token", &authCtx.AccessToken)
	if session.ID > 0 {
		c.Set("script_session", session)
	} else if !middleware.ClientAgreement(c, dao.User.UnderlyingDB(), user.ID, c.GetHeader(middleware.DeviceIDHeader)) {
		return
	}
	c.Next()
}

// UserSession is a read-only heartbeat; Auth already checked the current session.
func UserSession(c *gin.Context) {
	user, _ := c.Get("user")
	response := gin.H{"message": "ok", "status": ""}
	if value, ok := user.(*entity.User); ok && value != nil {
		response["status"] = value.Status
		response["role"] = normalizeUserRole(value.Role)
		if c.FullPath() == AdminSessionPath {
			// The restricted entry needs only this display identity. The full
			// personal profile and all ordinary APIs retain their IP guards.
			if !isUserEnabled(value) || !isAdminUser(value) {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"message": "无权限执行该操作"})
				return
			}
			response["status"] = "enabled"
			response["id"] = value.ID
			response["username"] = value.Username
			c.Header("Cache-Control", "no-store")
		}
		if ban := currentUserBanNotice(c, value); ban != nil {
			response["banReason"] = ban.Reason
			response["banExpiresAt"] = ban.ExpiresAt
		}
	}
	c.JSON(http.StatusOK, response)
}

// UserInfo 获取用户信息
func UserInfo(c *gin.Context) {
	v, _ := c.Get(`user`)
	user, ok := v.(*entity.User)
	if !ok || user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}

	// 普通用户也需要知道当前生效的充值下限、快捷金额与充值赠送档位，
	// 避免管理员在「等级与充值阶梯」调整后充值页仍停留在旧配置。
	// 读取失败时自动回退至服务层默认值，不影响用户信息接口本身。
	db := withDatabasePriority(dao.User.UnderlyingDB(), databaseRequestContext(c), dbqueue.PriorityLow)
	minimum := service.GetMinRechargeAmountWithDB(db)
	quickAmounts, promotionTiers := service.GetRechargeQuickAmountOptionsWithDB(db)
	response := struct {
		*entity.User
		MinRechargeAmount      float64                             `json:"minRechargeAmount"`
		RechargeQuickAmounts   []service.RechargeQuickAmountOption `json:"rechargeQuickAmounts"`
		RechargePromotionTiers []service.RechargePromotionTier     `json:"rechargePromotionTiers"`
		ScriptEscrowBalance    string                              `json:"scriptEscrowBalance,omitempty"`
		BanReason              string                              `json:"banReason,omitempty"`
		BanExpiresAt           *time.Time                          `json:"banExpiresAt,omitempty"`
	}{
		User:                   user,
		MinRechargeAmount:      minimum,
		RechargeQuickAmounts:   quickAmounts,
		RechargePromotionTiers: promotionTiers,
	}
	// An unavailable escrow read is not a confirmed zero and must not block
	// the rest of the user's profile.
	response.ScriptEscrowBalance, _ = service.GetUserScriptEscrowBalanceWithDB(db, user.ID)
	if ban := currentUserBanNotice(c, user); ban != nil {
		response.BanReason = ban.Reason
		response.BanExpiresAt = ban.ExpiresAt
	}
	c.JSON(http.StatusOK, response)
}

func currentUserBanNotice(c *gin.Context, user *entity.User) *entity.UserBan {
	if !strings.EqualFold(user.Status, service.UserBanStatusBanned) {
		return nil
	}
	ban, err := service.ActiveUserBanWithDB(dao.User.UnderlyingDB().WithContext(c.Request.Context()), user.ID, time.Now())
	if err != nil {
		logger.SysWarn("读取账号封禁提示失败：" + err.Error())
	}
	return ban
}

func writeUserLoginResponse(c *gin.Context, user *entity.User, token string) {
	setAuthCookie(c, token)
	response := gin.H{"message": "user login", "jwt": token, "status": user.Status}
	if ban := currentUserBanNotice(c, user); ban != nil {
		response["banReason"] = ban.Reason
		response["banExpiresAt"] = ban.ExpiresAt
	}
	c.JSON(http.StatusOK, response)
}

// UserLogin 用户登录
func UserLogin(c *gin.Context) {
	var payload struct {
		Username     string `json:"username"`
		Password     string `json:"password"`
		CaptchaToken string `json:"captchaToken"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}

	// 两套登录限流的前置检查（45-*.md §0.1.4 四-1）。
	//
	// 普通登录**同时受两个维度约束**：
	//   account —— 按 username 计数，可被管理员关闭（login_rate_limit_enabled）
	//   ip      —— **仅当该 IP 在黑名单中**时生效，按 IP 计数，不可关闭
	//
	// 为什么被拉黑 IP 从普通入口也要受 IP 维度约束：否则攻击者被拉黑后
	// 换普通登录入口继续爆破，就绕过了管理员入口的那层防护。
	// 两套任一超限即拒绝。
	loginGate := beginLoginRateLimit(c)
	if loginGate == nil {
		return
	}
	// 账号维度的前置锁定检查**必须在验证凭据之前**：否则已锁定的账号
	// 只要提交正确密码就能登录，锁定形同虚设（实测发现的第一版缺陷）。
	if loginGate.checkAccountLocked(payload.Username) {
		return
	}

	if err := util.ValidateBcryptPasswordBytes(payload.Password); err != nil {
		loginGate.failAccount(payload.Username, "用户名或密码错误")
		return
	}

	captchaToken := strings.TrimSpace(payload.CaptchaToken)
	if err := consumeCaptchaTokenWithDB(captchaToken, service.CaptchaSceneLoginPassword, strings.TrimSpace(c.ClientIP())); err != nil {
		if respondCaptchaUnavailable(c, err) {
			return
		}
		loginGate.failAccount(payload.Username, err.Error())
		return
	}

	us := dao.User
	user, err := us.Where(us.Username.Eq(strings.TrimSpace(payload.Username))).First()
	if err != nil {
		// 账号不存在**也计数**：key 用输入的 username（归一化后），**不查库** ——
		// 否则可以靠「是否被锁」反推账号是否存在。
		loginGate.failAccount(payload.Username, "用户名或密码错误")
		return
	}
	passwordMatches, needsUpgrade := util.VerifyPassword(user.Password, payload.Password)
	if !passwordMatches {
		loginGate.failAccount(payload.Username, "用户名或密码错误")
		return
	}
	if err := refreshSessionBan(user); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "账号状态暂时无法确认，请稍后重试"})
		return
	}
	if !isUserAppealSessionAllowed(user) {
		loginGate.failAccount(payload.Username, "用户已被禁用")
		return
	}
	passwordUpgrade := ""
	if needsUpgrade {
		passwordUpgrade, err = util.HashPassword(payload.Password)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "登录信息更新失败"})
			return
		}
	}
	token, err := service.IssueUserLoginJWTWithDB(dao.User.UnderlyingDB().WithContext(c.Request.Context()), user, c.ClientIP(), passwordUpgrade)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "登录信息更新失败"})
		return
	}
	// 成功：两个维度都清零（含 window_start 重置，「连续」语义）。
	loginGate.succeed(payload.Username)
	bindSuccessfulVerification(*user, captchaToken, service.CaptchaSceneLoginPassword, service.SMSVerificationEvidence{})
	recordAccountAudit(c, user, "auth", logActionLogin, "用户登录成功", map[string]any{"status": "success", "message": "用户登录成功", "scene": "password"})
	// ⚠️ 登录路径**既不登记设备、也不做设备准入**（2026-11-17 用户定案）。
	//
	// 用户口径（原话）：「Web UI 登录不需要查看设备上限，确保只能在一个设备登录即可」。
	//
	// 两件事分开看：
	//
	//  1. 设备池（X-Device-Id）只约束 chaoxing 调 API 的台数，由
	//     middleware.DeviceLimit 在 /api/search 等业务路由上判定并登记。
	//     Web UI 登录不占那批名额，也不该出现在「我的设备」里。
	//
	//  2. Web UI 的「只能一台设备登录」由**会话**机制保证，与设备池无关：
	//     IssueUserLoginJWTWithDB 每次登录都生成新的 login_session_id 写回 users，
	//     JWT 里带 `sid` claim；Auth 中间件比对不一致即视为失效。
	//     所以新设备登录会让旧设备的 JWT 立刻作废 —— 这正是「单设备登录」。
	//
	// 为什么必须把 enforceAccountDeviceLimit 也去掉：登录时拿不到 chaoxing 的
	// X-Device-Id，只能退化成 UA 哈希当设备标识。那个哈希与 API 路径的
	// device_id 不是同一个键，于是会出现「登录被设备池拦下、但该设备调 API 完全正常」
	// 的自相矛盾状态，且拦截依据是一台从未登记过的「幽灵设备」。
	writeUserLoginResponse(c, user, token)
}

// UserRegister 公开注册
func UserRegister(c *gin.Context) {
	enabled, err := service.GetRegisterEnabledWithDB(withDatabasePriority(dao.User.UnderlyingDB(), databaseRequestContext(c), dbqueue.PriorityLow))
	if err != nil {
		c.JSON(400, gin.H{
			"message": "注册配置读取失败",
		})
		return
	}
	if !enabled {
		c.JSON(400, gin.H{
			"message": "未开放注册",
		})
		return
	}

	var payload struct {
		Username              string `json:"username"`
		Password              string `json:"password"`
		Nickname              string `json:"nickname"`
		Phone                 string `json:"phone"`
		SMSCode               string `json:"smsCode"`
		CaptchaToken          string `json:"captchaToken"`
		RegistrationFlowToken string `json:"registrationFlowToken"`
		// InviteCode 是可选邀请码：只在注册时生效，注册后不可改绑。
		// 总开关关闭时该字段被静默忽略（不报错），老客户端不带它也能注册。
		InviteCode string `json:"inviteCode"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(400, gin.H{
			"message": "参数错误",
		})
		return
	}
	username := strings.TrimSpace(payload.Username)
	password := strings.TrimSpace(payload.Password)
	nickname := strings.TrimSpace(payload.Nickname)
	rawPhone := payload.Phone
	smsCode := strings.TrimSpace(payload.SMSCode)
	if username == "" || password == "" {
		c.JSON(400, gin.H{
			"message": "用户名和密码不能为空",
		})
		return
	}
	if err := validateAdminManagedPassword(password); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	if err := util.ValidateRestrictedName(username, util.UsernameMaxLength, "用户名"); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	if rawPhone == "" || smsCode == "" {
		c.JSON(400, gin.H{
			"message": "手机号和验证码不能为空",
		})
		return
	}
	if err := validatePasswordComplexity(password); err != nil {
		c.JSON(400, gin.H{
			"message": err.Error(),
		})
		return
	}
	phone, err := service.NormalizeMainlandPhoneInput(rawPhone)
	if err != nil {
		c.JSON(400, gin.H{"message": err.Error()})
		return
	}
	// 手机号黑名单（46-*.md §3.1，BL-3）：**必须在消费图形/短信验证码与建用户之前**。
	// 放到事务里判定就晚了 —— 那一步已经消耗掉一条短信验证码，命中后回滚也退不回来。
	// 判定只读进程内缓存快照（开关关闭时连读都没有），不产生业务库写。
	if rejectBlacklistedPhone(c, phone) {
		return
	}
	registrationFlowToken := strings.TrimSpace(payload.RegistrationFlowToken)
	inviteCode := strings.TrimSpace(payload.InviteCode)
	var smsEvidence service.SMSVerificationEvidence
	if registrationFlowToken != "" {
		hashedPassword, err := util.HashPassword(password)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "注册失败"})
			return
		}
		now := time.Now()
		user := entity.User{
			Username:       username,
			Password:       hashedPassword,
			Nickname:       nickname,
			Role:           "user",
			Status:         "enabled",
			Balance:        0,
			RegisterSource: "public",
			ParentID:       0,
			Perms:          "",
			Phone:          &phone,
			PhoneBoundAt:   &now,
			RegisterIP:     strings.TrimSpace(c.ClientIP()),
		}
		db := dao.User.UnderlyingDB()
		err = wechatRegisterFlowStore.Consume(registrationFlowToken, time.Now(), func(wechatID string) error {
			// 微信黑名单（46-*.md §3.1，BL-3）：微信注册同样要拦。
			//
			// 判定放在 consume 回调的**最前面**：此时 OpenID 刚从扫码/验证码流程
			// 里取到，而图形验证码与短信验证码还没被消耗、用户也还没建 ——
			// 被拉黑的人不会因此白烧一条短信。
			//
			// 命中后由外层统一 Release 掉这个注册流程（与手机号冲突分支一致）：
			// Consume 在回调返回错误时不会置 released，留着它只会让用户反复重试
			// 同一个被拉黑的扫码结果。
			if match, hit := service.BlacklistWechatGate(db, wechatID, blacklistGateMeta(c)); hit {
				return service.NewBlacklistBlockedError(match)
			}
			boundAt := time.Now()
			user.WechatID = &wechatID
			user.WechatBoundAt = &boundAt
			return db.Transaction(func(tx *gorm.DB) error {
				if err := service.ConsumeCaptchaTokenInTx(tx, strings.TrimSpace(payload.CaptchaToken), service.CaptchaSceneRegisterSubmit, strings.TrimSpace(c.ClientIP())); err != nil {
					return err
				}
				evidence, err := service.VerifySMSCodeDetailedInTx(tx, phone, service.SMSSceneRegister, smsCode)
				if err != nil {
					return err
				}
				smsEvidence = evidence
				bonusAmount, err := service.GetNewUserBonusAmountWithDB(tx)
				if err != nil {
					return err
				}
				if err := service.CreateUserWithNewUserBonusInTx(tx, &user, service.NewUserBonusOptions{
					Enabled: true,
					Amount:  bonusAmount,
					Source:  service.RegistrationBonusSourcePublicRegister,
				}); err != nil {
					return err
				}
				return applyReferralOnRegister(tx, &user, inviteCode)
			})
		})
		if err != nil {
			if respondCaptchaUnavailable(c, err) {
				return
			}
			service.SyncSMSVerificationFailureWithDB(db, phone, service.SMSSceneRegister)
			// 微信黑名单命中：403（只回 reason），并释放注册流程。
			// 必须先于通用 400 分支判断，否则被拦的人看到的是 400 + reason，
			// 客户端会当成「参数错误」而不会当成「被封禁」。
			if match, blocked := service.ResolveBlacklistBlocked(err); blocked {
				_ = wechatRegisterFlowStore.Release(registrationFlowToken)
				respondBlacklistBlocked(c, match)
				return
			}
			status := http.StatusBadRequest
			message := err.Error()
			if errors.Is(err, service.ErrWechatRegisterFlowInvalid) {
				status = http.StatusUnauthorized
			} else if errors.Is(err, service.ErrWechatRegisterFlowExpired) {
				status = http.StatusGone
			} else if isPhoneBindingError(err) {
				_ = wechatRegisterFlowStore.Release(registrationFlowToken)
				status = http.StatusConflict
			} else if isUserRegisterConflictError(err) {
				_ = wechatRegisterFlowStore.Release(registrationFlowToken)
				status = http.StatusConflict
				message = "用户名、手机号或微信已绑定"
			}
			c.JSON(status, gin.H{"message": message})
			return
		}
		recordCommittedRegistrationBrowser(c, user.ID, user.RegisterIP)
		bindSuccessfulVerification(user, payload.CaptchaToken, service.CaptchaSceneRegisterSubmit, smsEvidence)
		evaluateUserLevelAfterRegister(user.ID)
		recordAccountAudit(c, &user, "auth", 12, "用户注册成功", map[string]any{"status": "success", "message": "用户注册成功", "scene": "wechat_register"})
		c.JSON(http.StatusOK, user)
		return
	}
	// 检测用户名是否被使用
	_, err = dao.User.Where(dao.User.Username.Eq(username)).First()
	if err == nil {
		c.JSON(400, gin.H{
			"message": "用户名已经被使用",
		})
		return
	}
	now := time.Now()
	hashedPassword, err := util.HashPassword(password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "注册失败"})
		return
	}
	user := entity.User{
		Username:       username,
		Password:       hashedPassword,
		Nickname:       nickname,
		Role:           "user",
		Status:         "enabled",
		Balance:        0,
		RegisterSource: "public",
		ParentID:       0,
		Perms:          "",
		Phone:          &phone,
		PhoneBoundAt:   &now,
		// 记录注册来源 IP，便于在用户管理里核验账号来源。
		RegisterIP: strings.TrimSpace(c.ClientIP()),
	}

	failureMessage := "注册失败"
	err = dao.User.UnderlyingDB().Transaction(func(tx *gorm.DB) error {
		if err := consumeRegisterCaptchaTokenInTx(tx, strings.TrimSpace(payload.CaptchaToken), service.CaptchaSceneRegisterSubmit, strings.TrimSpace(c.ClientIP())); err != nil {
			failureMessage = err.Error()
			return err
		}
		evidence, err := verifyRegisterSMSCodeInTx(tx, phone, service.SMSSceneRegister, smsCode)
		if err != nil {
			failureMessage = err.Error()
			return err
		}
		smsEvidence = evidence
		bonusAmount, err := service.GetNewUserBonusAmountWithDB(tx)
		if err != nil {
			failureMessage = "新用户赠送配置读取失败"
			return err
		}
		err = service.CreateUserWithNewUserBonusInTx(tx, &user, service.NewUserBonusOptions{
			Enabled: true,
			Amount:  bonusAmount,
			Source:  service.RegistrationBonusSourcePublicRegister,
		})
		if isPhoneBindingError(err) {
			failureMessage = err.Error()
			return err
		}
		if err != nil {
			return err
		}
		if err := applyReferralOnRegister(tx, &user, inviteCode); err != nil {
			failureMessage = referralRegisterFailureMessage(err)
			return err
		}
		return nil
	})
	if err != nil {
		if respondCaptchaUnavailable(c, err) {
			return
		}
		service.SyncSMSVerificationFailureWithDB(dao.User.UnderlyingDB(), phone, service.SMSSceneRegister)
		c.JSON(http.StatusBadRequest, gin.H{"message": failureMessage})
		return
	}
	recordCommittedRegistrationBrowser(c, user.ID, user.RegisterIP)
	bindSuccessfulVerification(user, payload.CaptchaToken, service.CaptchaSceneRegisterSubmit, smsEvidence)
	evaluateUserLevelAfterRegister(user.ID)
	recordAccountAudit(c, &user, "auth", 12, "用户注册成功", map[string]any{"status": "success", "message": "用户注册成功", "scene": "register"})
	c.JSON(200, user)
}

// evaluateUserLevelAfterRegister 在注册成功后立即给新用户评一次等级（137 §10.3 / A1-6）。
//
// ## 为什么必须有这一步
//
// 等级评估在此之前只有三个触发器（recharge / consumption / refund），**全部要求
// 用户已经有账单**。而新注册用户的累计充值/消费都是 0、账单也是空的，于是
// `users.level_id` 一直是 0（无等级）。后果不是「等级显示空白」这么轻：
// 设备上限的权威入口 `service.EffectiveDeviceLimit` 在 level_id=0 时按 fail-open
// 返回「不限」—— 于是**设备上限对每一个新用户永久不生效**，且不报任何错。
//
// ## 三条纪律
//
//  1. **fail-open**：评估失败只记 SysLog，绝不影响注册结果。注册是不可逆的
//     用户可见动作，把它绑在一次「权益计算」上会让 DB 抖一下就注册失败。
//     失败不丢功能：存量回填（registry 侧）与下次充值/消费触发都会补上。
//  2. **在注册事务之后**：此处调用点位于事务提交之后（响应写出之前），
//     因此评估能看到已落库的用户行。放进事务里会让「等级表未就绪」
//     这类可降级问题把注册本身回滚掉。
//  3. **同步而不是 goroutine**：新用户紧接着就会用设备上限判定（首次登录），
//     异步评估存在「登录时 level_id 还是 0 ⇒ 不限 ⇒ 多设备被放进来」的窗口。
//     这条评估只是一次两级查询 + 一次可能不发生的写入，代价远小于竞态。
func evaluateUserLevelAfterRegister(userID int32) {
	if userID <= 0 {
		return
	}
	db := dao.User.UnderlyingDB()
	if db == nil {
		return
	}
	// Session(NewDB:true)：dao 句柄的 Statement 已解析成 users 模型，
	// 拿它去操作 user_levels / user_level_histories 会 panic（本仓实测踩过）。
	session := db.Session(&gorm.Session{NewDB: true})
	if _, err := service.EvaluateUserLevelWithDB(session, userID, entity.UserLevelTriggerRegister); err != nil {
		logger.SysLog("注册后等级评估失败（fail-open，不影响注册；回填与下次账单触发会补上）：" + logger.RedactSecrets(err.Error()))
	}
}

// applyReferralOnRegister 在注册事务内完成邀请归因并生成新用户自己的邀请码。
//
// 语义（对应 04 稿 3.6 节）：
//   - 注册始终生成邀请码并保留有效邀请关系；返佣开关只控制奖励发放。
//   - inviteCode 为空：只生成自己的邀请码；
//   - inviteCode 非法 / 自邀：返回业务错误，整个注册事务回滚（用户必须改输入重来）；
//   - 生成邀请码失败：**不阻断注册** —— 邀请码是附加权益，下次可补发。
//
// 邀请码只在注册时生效，注册后不可改绑（绑定入口只有这里）。
func applyReferralOnRegister(tx *gorm.DB, user *entity.User, inviteCode string) error {
	if tx == nil || user == nil || user.ID <= 0 {
		return nil
	}
	if code := strings.TrimSpace(inviteCode); code != "" {
		invite, err := service.ResolveReferralInviterWithDB(tx, code)
		if err != nil {
			return err
		}
		if err := service.BindReferralInviterInTx(tx, user, invite); err != nil {
			return err
		}
	}
	// 生成自己的邀请码失败不影响注册结果：记录日志后继续。
	if _, err := service.RegisterReferralInviteForNewUser(tx, user.ID); err != nil {
		logger.SysWarn("新用户邀请码生成失败（不影响注册，可稍后补发）：" + logger.RedactSecrets(err.Error()))
	}
	return nil
}

// referralRegisterFailureMessage 把邀请相关错误翻成给用户看的注册失败原因。
func referralRegisterFailureMessage(err error) string {
	switch {
	case errors.Is(err, service.ErrReferralCodeInvalid):
		return "邀请码无效"
	case errors.Is(err, service.ErrReferralSelfInvite):
		return "不能使用自己的邀请码"
	case errors.Is(err, service.ErrReferralAlreadyBound):
		return "该账户已绑定邀请人，不能再次绑定"
	}
	return "注册失败"
}

func isUserRegisterConflictError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, marker := range []string{
		"unique constraint failed", // SQLite
		"duplicate entry",          // MySQL/MariaDB
		"duplicate key",            // MySQL/Postgres
		"unique violation",         // Postgres
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func isPhoneBindingError(err error) bool {
	return errors.Is(err, service.ErrPhoneAlreadyBound) || errors.Is(err, service.ErrPhoneBindingConflict)
}

func SendPublicSMSCode(c *gin.Context) {
	var payload struct {
		Phone        string `json:"phone"`
		Scene        string `json:"scene"`
		CaptchaToken string `json:"captchaToken"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(400, gin.H{"message": "参数错误"})
		return
	}
	phone, err := service.NormalizeMainlandPhoneInput(payload.Phone)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	// 手机号黑名单（46-*.md §3.1，BL-3）：在消费人机验证与发送付费短信之前拦截。
	if rejectBlacklistedPhone(c, phone) {
		return
	}
	captchaScene := service.CaptchaSceneSMSSendRegister
	if strings.TrimSpace(payload.Scene) == service.SMSSceneLogin {
		captchaScene = service.CaptchaSceneSMSSendLogin
	}
	input := service.SendSMSCodeInput{
		Phone:     phone,
		Scene:     strings.TrimSpace(payload.Scene),
		RequestIP: strings.TrimSpace(c.ClientIP()),
	}
	sendSMSWithIdempotency(c, "public-sms", "send-code", payload,
		func() error {
			return consumeSMSCaptcha(payload.CaptchaToken, captchaScene, input.RequestIP, &input)
		},
		func() error { return sendPublicSMSCodeWithDB(input) })
}

func SendUserPhoneChangeSMSCode(c *gin.Context) {
	operator, ok := c.Get("user")
	if !ok || operator == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}
	currentUser, ok := operator.(*entity.User)
	if !ok || currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}

	var payload struct {
		Phone        string `json:"phone"`
		CaptchaToken string `json:"captchaToken"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	phone, err := service.NormalizeMainlandPhoneInput(payload.Phone)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	// 手机号黑名单（46-*.md §3.1，BL-3）：在消费人机验证与发送付费短信之前拦截。
	if rejectBlacklistedPhone(c, phone) {
		return
	}
	input := service.SendSMSCodeInput{
		Phone:        phone,
		Scene:        service.SMSSceneChangePhone,
		RequestIP:    strings.TrimSpace(c.ClientIP()),
		TargetUserID: currentUser.ID,
	}
	sendSMSWithIdempotency(c, fmt.Sprintf("user:%d", currentUser.ID), "sms-change-phone", payload,
		func() error {
			return consumeSMSCaptcha(payload.CaptchaToken, service.CaptchaSceneSMSSendChangePhone, input.RequestIP, &input)
		},
		func() error { return sendUserPhoneChangeSMSCodeWithDB(input) })
}

func sendSMSWithIdempotency(c *gin.Context, scope, operation string, payload any, consumeCaptcha, send func() error) {
	key := c.GetHeader("Idempotency-Key")
	if key == "" {
		if err := consumeCaptcha(); err != nil {
			respondCaptchaFailure(c, err)
			return
		}
		if err := send(); err != nil {
			if respondBlacklistBlockedError(c, err) {
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "发送成功，请注意查收"})
		return
	}
	request, err := json.Marshal(payload)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	db := dao.User.UnderlyingDB()
	record, fresh, err := service.ClaimIdempotencyWithDB(db, scope, operation, key, request)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, service.ErrIdempotencyConflict) {
			status = http.StatusConflict
		} else if errors.Is(err, service.ErrIdempotencyKeyInvalid) {
			status = http.StatusBadRequest
		}
		c.JSON(status, gin.H{"message": err.Error()})
		return
	}
	if !fresh {
		if record.Status == service.IdempotencyStatusSucceeded {
			c.Data(record.HTTPStatus, "application/json; charset=utf-8", []byte(record.ResponseJSON))
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"status": "pending", "message": "短信发送结果待核对，请勿重复发送"})
		return
	}
	if err := consumeCaptcha(); err != nil {
		_ = service.ReleaseIdempotencyWithDB(db, record.ID)
		respondCaptchaFailure(c, err)
		return
	}
	if err := send(); err != nil {
		_ = service.MarkIdempotencyUnknownWithDB(db, record.ID)
		c.JSON(http.StatusAccepted, gin.H{"status": "pending", "message": "短信发送结果待核对，请勿重复发送"})
		return
	}
	response := []byte(`{"message":"发送成功，请注意查收"}`)
	if err := service.CompleteIdempotencyWithDB(db, record.ID, http.StatusOK, response); err != nil {
		_ = service.MarkIdempotencyUnknownWithDB(db, record.ID)
		c.JSON(http.StatusAccepted, gin.H{"status": "pending", "message": "短信发送结果待核对，请勿重复发送"})
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", response)
}

type phoneChangeFailureState struct {
	failCount   int
	windowStart time.Time
	lockedUntil time.Time
}

type phoneChangeRateLimiter struct {
	mu      sync.Mutex
	entries map[string]phoneChangeFailureState
	now     func() time.Time
}

var defaultPhoneChangeRateLimiter = &phoneChangeRateLimiter{
	entries: map[string]phoneChangeFailureState{},
	now:     time.Now,
}

func phoneChangeRateLimitPolicy() service.LoginRateLimitPolicy {
	return service.LoginRateLimitPolicy{
		Scope:          entity.LoginAttemptScopeAccount,
		Enabled:        true,
		MaxAttempts:    5,
		WindowMinutes:  15,
		LockoutMinutes: 15,
	}
}

func phoneChangeSubjectKey(userID int32) string {
	return service.NormalizeLoginAccountKey("phone_change:" + strconv.Itoa(int(userID)))
}

func (l *phoneChangeRateLimiter) evictLocked(now time.Time, window time.Duration) {
	for key, state := range l.entries {
		if now.After(state.lockedUntil) && now.Sub(state.windowStart) > window {
			delete(l.entries, key)
		}
	}
}

func (l *phoneChangeRateLimiter) check(key string, policy service.LoginRateLimitPolicy, now time.Time) service.LoginLockout {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.evictLocked(now, time.Duration(policy.WindowMinutes)*time.Minute)
	state, ok := l.entries[key]
	if !ok {
		return service.LoginLockout{MaxAttempts: policy.MaxAttempts, Scope: policy.Scope}
	}
	if !state.lockedUntil.IsZero() && now.Before(state.lockedUntil) {
		return service.LoginLockout{
			Locked:      true,
			Until:       state.lockedUntil,
			Remaining:   state.lockedUntil.Sub(now),
			FailCount:   state.failCount,
			MaxAttempts: policy.MaxAttempts,
			Scope:       policy.Scope,
		}
	}
	return service.LoginLockout{FailCount: state.failCount, MaxAttempts: policy.MaxAttempts, Scope: policy.Scope}
}

func (l *phoneChangeRateLimiter) recordFailure(key string, policy service.LoginRateLimitPolicy, now time.Time) service.LoginLockout {
	window := time.Duration(policy.WindowMinutes) * time.Minute
	l.mu.Lock()
	defer l.mu.Unlock()
	l.evictLocked(now, window)
	state := l.entries[key]
	if state.windowStart.IsZero() || now.Sub(state.windowStart) > window {
		state.failCount = 1
		state.windowStart = now
	} else {
		state.failCount++
	}
	result := service.LoginLockout{MaxAttempts: policy.MaxAttempts, Scope: policy.Scope}
	if state.failCount >= policy.MaxAttempts {
		state.lockedUntil = now.Add(time.Duration(policy.LockoutMinutes) * time.Minute)
		state.failCount = 0
		state.windowStart = now
		result.Locked = true
		result.Until = state.lockedUntil
		result.Remaining = time.Duration(policy.LockoutMinutes) * time.Minute
	}
	result.FailCount = state.failCount
	l.entries[key] = state
	return result
}

func (l *phoneChangeRateLimiter) clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

func (l *phoneChangeRateLimiter) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = map[string]phoneChangeFailureState{}
}

func checkPhoneChangeRateLimited(c *gin.Context, userID int32) bool {
	policy := phoneChangeRateLimitPolicy()
	key := phoneChangeSubjectKey(userID)
	now := defaultPhoneChangeRateLimiter.now()
	if db := adminLoginDB(); db != nil && db.Migrator().HasTable(entity.TableNameLoginAttempt) {
		if lockout, err := service.CheckLoginLockoutWithDB(db, policy, key, now); err == nil && lockout.Locked {
			minutes := lockout.RemainingMinutesCeil()
			c.Header("Retry-After", strconv.Itoa(minutes*60))
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"code":              http.StatusTooManyRequests,
				"message":           fmt.Sprintf("验证码校验失败次数过多，请 %d 分钟后再试", minutes),
				"retryAfterSeconds": int(lockout.Remaining.Seconds()) + 1,
				"remainingMinutes":  minutes,
			})
			return true
		}
	}
	if lockout := defaultPhoneChangeRateLimiter.check(key, policy, now); lockout.Locked {
		minutes := lockout.RemainingMinutesCeil()
		c.Header("Retry-After", strconv.Itoa(minutes*60))
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
			"code":              http.StatusTooManyRequests,
			"message":           fmt.Sprintf("验证码校验失败次数过多，请 %d 分钟后再试", minutes),
			"retryAfterSeconds": int(lockout.Remaining.Seconds()) + 1,
			"remainingMinutes":  minutes,
		})
		return true
	}
	return false
}

func recordPhoneChangeRateLimitFailure(c *gin.Context, userID int32, message string) {
	policy := phoneChangeRateLimitPolicy()
	key := phoneChangeSubjectKey(userID)
	now := defaultPhoneChangeRateLimiter.now()
	var lockout service.LoginLockout
	if db := adminLoginDB(); db != nil && db.Migrator().HasTable(entity.TableNameLoginAttempt) {
		lockout, _ = service.RecordLoginFailureWithDB(db, policy, key, now)
	}
	memLockout := defaultPhoneChangeRateLimiter.recordFailure(key, policy, now)
	if !lockout.Locked && memLockout.Locked {
		lockout = memLockout
	}
	if lockout.Locked {
		minutes := lockout.RemainingMinutesCeil()
		c.Header("Retry-After", strconv.Itoa(minutes*60))
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
			"code":              http.StatusTooManyRequests,
			"message":           fmt.Sprintf("验证码校验失败次数过多，请 %d 分钟后再试", minutes),
			"retryAfterSeconds": int(lockout.Remaining.Seconds()) + 1,
			"remainingMinutes":  minutes,
		})
		return
	}
	c.JSON(http.StatusBadRequest, gin.H{"message": message})
}

func clearPhoneChangeRateLimit(userID int32) {
	policy := phoneChangeRateLimitPolicy()
	key := phoneChangeSubjectKey(userID)
	now := defaultPhoneChangeRateLimiter.now()
	defaultPhoneChangeRateLimiter.clear(key)
	if db := adminLoginDB(); db != nil && db.Migrator().HasTable(entity.TableNameLoginAttempt) {
		_ = service.ClearLoginAttemptsOnSuccessWithDB(db, policy, key, now)
	}
}

func UpdateCurrentUserPhone(c *gin.Context) {
	operator, ok := c.Get("user")
	if !ok || operator == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}
	currentUser, ok := operator.(*entity.User)
	if !ok || currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}

	var payload struct {
		Phone   string `json:"phone"`
		SMSCode string `json:"smsCode"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	if strings.TrimSpace(payload.Phone) == "" || strings.TrimSpace(payload.SMSCode) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"message": "手机号和验证码不能为空"})
		return
	}
	phone, err := service.NormalizeMainlandPhoneInput(payload.Phone)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	// 手机号黑名单（46-*.md §3.1，BL-3）：换绑判定的是**新手机号**，不是旧号。
	// 判定在 verifySMSCodeWithDB **之前**：被拉黑的新号不该消耗一条验证码，
	// 也不该让「该号已被拉黑」以外的分支先报错（否则运营无法解释拦在哪一步）。
	if rejectBlacklistedPhone(c, phone) {
		return
	}
	if checkPhoneChangeRateLimited(c, currentUser.ID) {
		return
	}
	updated, err := updateUserPhoneWithVerificationWithDB(currentUser.ID, phone, strings.TrimSpace(payload.SMSCode))
	if err != nil {
		service.SyncSMSVerificationFailureWithDB(dao.User.UnderlyingDB(), phone, service.SMSSceneChangePhone)
		recordPhoneChangeRateLimitFailure(c, currentUser.ID, err.Error())
		return
	}
	clearPhoneChangeRateLimit(currentUser.ID)
	if !samePhone(currentUser.Phone, updated.Phone) {
		recordAccountAudit(c, &updated, "user", 15, "用户修改手机号", map[string]any{"status": "success", "message": "手机号修改成功", "targetUserId": updated.ID, "before": map[string]any{"phone": auditPhoneValue(currentUser.Phone)}, "after": map[string]any{"phone": auditPhoneValue(updated.Phone)}})
	}
	c.JSON(http.StatusOK, updated)
}

// UpdateCurrentUserProfile updates only the authenticated user's username and nickname.
func UpdateCurrentUserProfile(c *gin.Context) {
	operator, ok := c.Get("user")
	if !ok || operator == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}
	currentUser, ok := operator.(*entity.User)
	if !ok || currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}

	var payload struct {
		Username string `json:"username"`
		Nickname string `json:"nickname"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}

	updated, err := service.UpdateCurrentUserProfileWithDB(dao.User.UnderlyingDB(), currentUser.ID, service.UpdateUserProfileInput{
		Username: payload.Username,
		Nickname: payload.Nickname,
	})
	if err != nil {
		if errors.Is(err, service.ErrUserProfileUsernameTaken) || isUserRegisterConflictError(err) {
			c.JSON(http.StatusConflict, gin.H{"message": "用户名已经被使用"})
			return
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	if currentUser.Username != updated.Username || currentUser.Nickname != updated.Nickname {
		recordAccountAudit(c, &updated, "user", 16, "用户修改资料", map[string]any{"status": "success", "message": "用户资料修改成功", "targetUserId": updated.ID, "before": map[string]any{"username": currentUser.Username, "nickname": currentUser.Nickname}, "after": map[string]any{"username": updated.Username, "nickname": updated.Nickname}})
	}
	c.JSON(http.StatusOK, updated)
}

func BindCurrentUserWechat(c *gin.Context) {
	operator, ok := c.Get("user")
	if !ok || operator == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}
	currentUser, ok := operator.(*entity.User)
	if !ok || currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}
	var payload struct {
		BindToken string `json:"bindToken"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	updated, err := bindCurrentUserWechatWithDB(strings.TrimSpace(payload.BindToken), currentUser.ID)
	if err != nil {
		// 微信黑名单命中（46-*.md §3.1，BL-3）：403 而不是 400。
		if respondBlacklistBlockedError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	// ⚠️ 换绑**不再**登记设备（2026-11-17 用户定案，与 UserLogin 同一理由）。
	//
	// 原注释说「换绑常发生在**新设备**上，那恰恰是第一次见到这台设备」——
	// 那个论证在旧设计（登录即登记）下成立，但设备池的语义已收窄为
	// 「chaoxing 调 API 的设备」。在 Web UI 里换绑微信不等于「新设备开始调 API」，
	// 记进设备表只会让「我的设备」堆一批从不调 API 的浏览器指纹。
	//
	// 真正的新设备识别由 chaoxing 首次请求时携带的 X-Device-Id 完成。
	c.JSON(http.StatusOK, updated)
}

func BindCurrentUserWechatByCode(c *gin.Context) {
	operator, ok := c.Get("user")
	if !ok || operator == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}
	currentUser, ok := operator.(*entity.User)
	if !ok || currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}
	var payload struct {
		Code string `json:"code"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil || strings.TrimSpace(payload.Code) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	settings, err := loadWechatLoginSettings()
	if err != nil || !settings.WechatLoginEnabled || !settings.WechatCodeLoginEnabled || strings.TrimSpace(settings.WechatAPIBaseURL) == "" || strings.TrimSpace(settings.WechatAPIBearerToken) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"message": "微信登录未开启或配置未完成"})
		return
	}
	updated, err := bindCurrentUserWechatByCodeWithDB(service.WechatCodeBindInput{
		Client: buildWechatLoginClientFromSettings(settings),
		Code:   strings.TrimSpace(payload.Code),
		UserID: currentUser.ID,
	})
	if err != nil {
		// 微信黑名单命中（46-*.md §3.1，BL-3）：403 而不是 400。
		if respondBlacklistBlockedError(c, err) {
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	// ⚠️ 换绑成功（验证码路径）**不再**登记设备，与 bindToken 路径同源同理。
	c.JSON(http.StatusOK, updated)
}

func UnbindCurrentUserWechat(c *gin.Context) {
	operator, ok := c.Get("user")
	if !ok || operator == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}
	currentUser, ok := operator.(*entity.User)
	if !ok || currentUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"message": "请重新登录"})
		return
	}
	updated, err := unbindCurrentUserWechatWithDB(currentUser.ID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, updated)
}

func UserSMSLogin(c *gin.Context) {
	var payload struct {
		Phone        string `json:"phone"`
		SMSCode      string `json:"smsCode"`
		CaptchaToken string `json:"captchaToken"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(400, gin.H{"message": "参数错误"})
		return
	}
	phone, err := service.NormalizeMainlandPhoneInput(payload.Phone)
	if err != nil {
		c.JSON(400, gin.H{"message": err.Error()})
		return
	}
	// 手机号黑名单（46-*.md §3.1，BL-3）。
	//
	// 位置：**在图形验证码与短信验证码之前**，也在 loginGate 计数之前。
	//   - 在验证码之前：被拉黑的号码不该消耗验证码（短信要花钱）；
	//   - 在 loginGate 之前：黑名单命中是**拒绝**而不是「一次登录失败」，
	//     不该记进爆破计数 —— 否则被拉黑者反复重试会把整个出口 IP 锁死，
	//     误伤同 NAT 后的正常用户（45-*.md §0.1.4 的分层语义）。
	if rejectBlacklistedPhone(c, phone) {
		return
	}
	// 短信登录**也要计数**（45-*.md §0.1.4 五-3）：它同样能撞号，
	// 且与密码登录共用同一个账号维度 key（手机号归一化后作为 username 的替代）。
	loginGate := beginLoginRateLimit(c)
	if loginGate == nil {
		return
	}
	// 账号维度前置检查（key 用归一化手机号，与密码登录共用同一维度）。
	if loginGate.checkAccountLocked(phone) {
		return
	}
	if err := consumeCaptchaTokenWithDB(strings.TrimSpace(payload.CaptchaToken), service.CaptchaSceneLoginSMS, strings.TrimSpace(c.ClientIP())); err != nil {
		if respondCaptchaUnavailable(c, err) {
			return
		}
		loginGate.failAccount(phone, err.Error())
		return
	}
	users, err := service.FindUsersByPhoneAliases(dao.User.UnderlyingDB(), phone)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "手机号绑定查询失败"})
		return
	}
	if len(users) > 1 {
		c.JSON(http.StatusBadRequest, gin.H{"message": service.ErrPhoneBindingConflict.Error()})
		return
	}
	if len(users) == 0 {
		loginGate.failAccount(phone, "该手机号未绑定账号，请先注册")
		return
	}
	user := users[0]
	if err := refreshSessionBan(&user); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "账号状态暂时无法确认，请稍后重试"})
		return
	}
	if !isUserAppealSessionAllowed(&user) {
		loginGate.failAccount(phone, "用户已被禁用")
		return
	}
	smsEvidence, err := verifySMSCodeWithDB(phone, service.SMSSceneLogin, payload.SMSCode)
	if err != nil {
		loginGate.failAccount(phone, err.Error())
		return
	}
	token, err := service.IssueUserLoginJWTWithDB(dao.User.UnderlyingDB().WithContext(c.Request.Context()), &user, c.ClientIP(), "")
	if err != nil {
		c.JSON(400, gin.H{"message": "登录信息更新失败"})
		return
	}
	loginGate.succeed(phone)
	bindSuccessfulVerification(user, payload.CaptchaToken, service.CaptchaSceneLoginSMS, smsEvidence)
	recordAccountAudit(c, &user, "auth", logActionLogin, "用户短信登录成功", map[string]any{"status": "success", "message": "用户短信登录成功", "scene": "sms"})
	// ⚠️ 短信登录同样**既不登记设备、也不做设备准入**（2026-11-17 用户定案，
	// 与密码登录完全同源同理）。
	//
	// 「只能一台设备登录」由 login_session_id（JWT 的 sid claim）保证，
	// 不靠设备池；设备池只约束 chaoxing 调 API 的台数。
	writeUserLoginResponse(c, &user, token)
}

func UserLogout(c *gin.Context) {
	if user := optionalLogoutUser(c); user != nil {
		// Public logout still clears anonymous/expired cookies, but a valid
		// Cookie-selected session must obey the same origin boundary as Auth.
		// Explicit Authorization retains precedence and extension compatibility.
		if strings.TrimSpace(c.GetHeader("Authorization")) == "" {
			if value, err := c.Cookie(authCookieName); err == nil && strings.TrimSpace(value) != "" && !cookieRequestContextAllowed(c) {
				c.JSON(http.StatusForbidden, gin.H{"message": "不支持跨源或跨站 Cookie 请求"})
				return
			}
		}
		if err := service.RevokeUserLoginSessionWithDB(dao.User.UnderlyingDB().WithContext(c.Request.Context()), user.ID, user.LoginSessionID); err != nil {
			logger.SysError("退出登录会话失效失败: " + logger.RedactSecrets(err.Error()))
		}
		recordAccountAudit(c, user, "auth", 13, "用户退出登录", map[string]any{"status": "success", "message": "用户退出登录"})
	}
	clearAuthCookie(c)
	c.JSON(http.StatusOK, gin.H{"message": "已退出登录"})
}

// UserList 用户列表
//
// 支持关键词搜索（用户名 / 昵称 / 手机号 / 微信 ID / 用户 ID）、角色与状态筛选，
// 并返回分页结果 {data, total, page, pageSize}。
func UserList(c *gin.Context) {
	operator, _ := c.Get(`user`)
	currentUser := operator.(*entity.User)
	if !isAdminUser(currentUser) {
		c.JSON(403, gin.H{
			"message": "无权限查看用户",
		})
		return
	}

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "10"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 10
	}

	db := withDatabasePriority(dao.User.UnderlyingDB(), databaseRequestContext(c), dbqueue.PriorityLow)
	now := time.Now()
	var total int64
	var users []userListRow
	read := func(tx *gorm.DB) error {
		bannedSQL, bannedArgs, err := service.UserBanListPredicate(tx, now)
		if err != nil {
			return err
		}
		query := buildUserListQuery(tx.Model(&entity.User{}), c.Query("keyword"), c.Query("role"), c.Query("status"), bannedSQL, bannedArgs)
		if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
			return err
		}
		offset := (page - 1) * pageSize
		if err := query.Select("users.*, CASE WHEN "+bannedSQL+" THEN 1 ELSE 0 END AS effective_banned", bannedArgs...).
			Order("users.id asc").Limit(pageSize).Offset(offset).Find(&users).Error; err != nil {
			return err
		}
		ownerIDs := make([]int32, len(users))
		for i := range users {
			ownerIDs[i] = users[i].ID
		}
		if len(ownerIDs) == 0 {
			return nil
		}
		// An unavailable escrow read must not turn into a confirmed zero or
		// prevent the administrator from reading the rest of the account row.
		readEscrow := func(db *gorm.DB) error {
			balances, err := service.GetUserScriptEscrowBalancesWithDB(db, ownerIDs)
			if err != nil {
				return err
			}
			for i := range users {
				users[i].ScriptEscrowBalance = balances[users[i].ID]
			}
			return nil
		}
		if tx.Dialector.Name() == "postgres" {
			// Roll back a failed optional query to a savepoint, keeping the wallet snapshot usable.
			_ = tx.Transaction(readEscrow)
		} else {
			_ = readEscrow(tx)
		}
		return nil
	}
	// Count and rows share the ban snapshot, and wallet and escrow must not
	// straddle a transfer. MariaDB may default to READ COMMITTED; SQLite has snapshot reads.
	var err error
	if db.Dialector.Name() != "sqlite" {
		err = db.Transaction(read, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	} else {
		err = db.Transaction(read)
	}
	if err != nil {
		c.JSON(400, gin.H{
			"message": "获取用户列表失败",
		})
		return
	}

	for i := range users {
		users[i].Status = userListEffectiveStatus(users[i].Status, users[i].Banned)
	}
	inviterIDs := make([]int32, 0, len(users))
	for i := range users {
		inviterIDs = append(inviterIDs, users[i].InvitedByUserID)
	}
	if names, lookupErr := service.LookupUsernamesWithDB(db, inviterIDs); lookupErr == nil {
		for i := range users {
			users[i].InvitedByUsername = names[users[i].InvitedByUserID]
		}
	}
	c.JSON(200, gin.H{
		"data":     users,
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	})
}

type userListRow struct {
	entity.User
	Banned              bool   `gorm:"column:effective_banned" json:"banned"`
	ScriptEscrowBalance string `gorm:"-" json:"scriptEscrowBalance,omitempty"`
	InvitedByUsername   string `gorm:"-" json:"invitedByUsername,omitempty"`
}

// userListEffectiveStatus changes only the displayed status. An independent
// disabled or closure restriction survives an overlapping account ban.
func userListEffectiveStatus(raw string, banned bool) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "disabled":
		return "disabled"
	case userStatusClosurePending:
		return userStatusClosurePending
	case "", userStatusEnabled, userStatusBanned:
		if banned {
			return userStatusBanned
		}
		return userStatusEnabled
	default:
		return raw
	}
}

// buildUserListQuery 组装用户列表的筛选条件。
func buildUserListQuery(query *gorm.DB, keyword, role, status, bannedSQL string, bannedArgs []any) *gorm.DB {
	if trimmedRole := strings.TrimSpace(role); trimmedRole != "" {
		query = query.Where("role = ?", trimmedRole)
	}
	const normalized = "LOWER(TRIM(users.status))"
	switch status = strings.ToLower(strings.TrimSpace(status)); status {
	case "":
	case userStatusBanned:
		query = query.Where(bannedSQL, bannedArgs...)
	case userStatusEnabled:
		query = query.Where(normalized+" IN ('', 'enabled', 'banned')").
			Where("NOT "+bannedSQL, bannedArgs...)
	default:
		query = query.Where(normalized+" = ?", status)
	}

	// 关键词按「纯子串」匹配（不使用 LIKE 通配符），按数据库方言使用 INSTR/STRPOS。
	condition, args := util.BuildInstrConditionForDB(query, keyword,
		"COALESCE(username, '')",
		"COALESCE(nickname, '')",
		"COALESCE(phone, '')",
		"COALESCE(wechat_id, '')",
	)
	if condition == "" {
		return query
	}
	return query.Where(condition, args...)
}

// CreateUser 创建用户
func CreateUser(c *gin.Context) {
	operator, _ := c.Get(`user`)
	currentUser := operator.(*entity.User)
	if !isAdminUser(currentUser) {
		c.JSON(403, gin.H{
			"message": "无权限创建用户",
		})
		return
	}

	var payload struct {
		Username       string   `json:"username"`
		Password       string   `json:"password"`
		Nickname       string   `json:"nickname"`
		Role           string   `json:"role"`
		Status         string   `json:"status"`
		Balance        float64  `json:"balance"`
		RegisterSource string   `json:"registerSource"`
		Phone          *string  `json:"phone"`
		Perms          string   `json:"perms"`
		GiftEnabled    *bool    `json:"giftEnabled"`
		GiftAmount     *float64 `json:"giftAmount"`
	}
	err := c.ShouldBindJSON(&payload)
	if err != nil {
		c.JSON(400, gin.H{
			"message": "参数错误",
		})
		return
	}

	user := entity.User{
		Username:       payload.Username,
		Password:       payload.Password,
		Nickname:       payload.Nickname,
		Role:           payload.Role,
		Status:         payload.Status,
		Balance:        payload.Balance,
		RegisterSource: payload.RegisterSource,
		Phone:          payload.Phone,
		Perms:          payload.Perms,
		// 后台建号记录的是**管理员当时的 IP**；这与「账号来源」语义一致：
		// 该账号确实是在这个地址被创建的。
		RegisterIP: strings.TrimSpace(c.ClientIP()),
	}
	user.Username = strings.TrimSpace(user.Username)
	user.Password = strings.TrimSpace(user.Password)
	user.Nickname = strings.TrimSpace(user.Nickname)
	if user.Phone != nil {
		if strings.TrimSpace(*user.Phone) == "" {
			user.Phone = nil
		} else {
			phone, err := service.NormalizeMainlandPhoneInput(*user.Phone)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
				return
			}
			user.Phone = &phone
			now := time.Now()
			user.PhoneBoundAt = &now
		}
	}
	if user.Username == "" || user.Password == "" {
		c.JSON(400, gin.H{
			"message": "用户名和密码不能为空",
		})
		return
	}
	if err := util.ValidateRestrictedName(user.Username, util.UsernameMaxLength, "用户名"); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	if err := validateAdminManagedPassword(user.Password); err != nil {
		c.JSON(400, gin.H{
			"message": err.Error(),
		})
		return
	}

	// 检测用户名是否被使用
	_, err = dao.User.Where(dao.User.Username.Eq(user.Username)).First()
	if err == nil {
		c.JSON(400, gin.H{
			"message": "用户名已经被使用",
		})
		return
	}

	user.ParentID = currentUser.ID
	user.Role = normalizeUserRole(user.Role)
	user.Status = normalizeUserStatus(user.Status)
	if strings.TrimSpace(user.RegisterSource) == "" {
		user.RegisterSource = "admin"
	}
	hashedPassword, err := util.HashPassword(user.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "创建用户失败"})
		return
	}
	user.Password = hashedPassword

	defaultBonusAmount, err := service.GetNewUserBonusAmountWithDB(dao.User.UnderlyingDB())
	if err != nil {
		c.JSON(400, gin.H{"message": "新用户赠送配置读取失败"})
		return
	}
	giftEnabled := true
	if payload.GiftEnabled != nil {
		giftEnabled = *payload.GiftEnabled
	}
	giftAmount := defaultBonusAmount
	if payload.GiftAmount != nil {
		giftAmount = *payload.GiftAmount
	}
	err = service.CreateUserWithNewUserBonusWithDB(dao.User.UnderlyingDB(), &user, service.NewUserBonusOptions{
		Enabled: giftEnabled,
		Amount:  giftAmount,
		Source:  service.RegistrationBonusSourceAdminCreate,
	})
	if err != nil {
		if errors.Is(err, service.ErrInvalidNewUserBonusAmount) || isPhoneBindingError(err) {
			c.JSON(400, gin.H{"message": err.Error()})
			return
		}
		c.JSON(400, gin.H{
			"message": "创建用户失败",
		})
		return
	}
	c.JSON(200, user)
}

// UpdateUser 更新用户基础信息
func UpdateUser(c *gin.Context) {
	operator, _ := c.Get(`user`)
	currentUser, _ := operator.(*entity.User)
	if !isAdminUser(currentUser) {
		c.JSON(403, gin.H{
			"message": "无权限修改",
		})
		return
	}
	userID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{
			"message": "参数错误",
		})
		return
	}

	target, err := dao.User.Where(dao.User.ID.Eq(int32(userID))).First()
	if err != nil {
		c.JSON(400, gin.H{
			"message": "用户不存在",
		})
		return
	}

	var payload struct {
		Nickname        string   `json:"nickname"`
		Role            string   `json:"role"`
		Status          string   `json:"status"`
		Balance         *float64 `json:"balance"`
		BalanceMode     string   `json:"balanceMode"`
		ShowInStatement *bool    `json:"showInStatement"`
		// BalanceBucket 选择调整哪个钱包桶（task_doc/70 需求 5b）：
		// principal=充值本金（可退，默认）/ gift=赠送金额（不可退）。
		// 不传等价于 principal，保证既有客户端行为不变。
		//
		// ⚠️ 少了这个字段时，前端传 bucket='gift' 会被 ShouldBindJSON 静默丢弃，
		// 调整退化成本金桶 —— 管理员以为在改赠送金额，实际改了可退本金。
		// 这是「helper 算对了但中间层把字段丢了」的典型形态。
		BalanceBucket       string `json:"balanceBucket"`
		Phone               string `json:"phone"`
		ForceReassignPhone  bool   `json:"forceReassignPhone"`
		WechatID            string `json:"wechatId"`
		ForceReassignWechat bool   `json:"forceReassignWechat"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(400, gin.H{
			"message": "参数错误",
		})
		return
	}

	var balanceInput service.UserBalanceAdjustmentInput
	// Legacy requests without a balance mode only update profile fields.
	adjustBalance := payload.Balance != nil && strings.TrimSpace(payload.BalanceMode) != ""
	if adjustBalance {
		balanceInput, err = service.NormalizeUserBalanceAdjustment(service.UserBalanceAdjustmentInput{
			Mode: payload.BalanceMode, Amount: *payload.Balance, ShowInStatement: payload.ShowInStatement,
			Bucket: payload.BalanceBucket, ClientIP: c.ClientIP(),
		})
		if err != nil {
			c.JSON(400, gin.H{"message": err.Error()})
			return
		}
	}
	previousProfile := *target
	err = dao.User.UnderlyingDB().Transaction(func(tx *gorm.DB) error {
		if _, err := service.UpdateUserPhoneWithDB(tx, target.ID, payload.Phone, payload.ForceReassignPhone); err != nil {
			return err
		}
		if _, err := service.UpdateUserWechatBindingWithDB(tx, target.ID, payload.WechatID, payload.ForceReassignWechat); err != nil {
			return err
		}
		// A profile edit does not carry the list's displayed state back into users.
		// Keep intentional status writes by legacy admin callers, but never let
		// an omitted, blank or unknown value implicitly enable the account.
		profile := map[string]any{
			"nickname": strings.TrimSpace(payload.Nickname), "role": normalizeUserRole(payload.Role),
		}
		switch status := strings.ToLower(strings.TrimSpace(payload.Status)); status {
		case userStatusEnabled, "disabled", userStatusClosurePending, userStatusBanned:
			profile["status"] = status
		}
		if err := tx.Model(&entity.User{}).Where("id = ?", target.ID).Updates(profile).Error; err != nil {
			return err
		}
		if adjustBalance {
			if _, err := service.AdjustUserBalanceInTx(tx, *currentUser, target.ID, balanceInput); err != nil {
				return err
			}
		}
		return tx.First(target, target.ID).Error
	})
	if err != nil {
		c.JSON(400, gin.H{"message": err.Error()})
		return
	}
	if !samePhone(previousProfile.Phone, target.Phone) {
		recordAccountAudit(c, currentUser, "user", 15, "管理员修改用户手机号", map[string]any{"status": "success", "message": "用户手机号修改成功", "targetUserId": target.ID, "before": map[string]any{"phone": auditPhoneValue(previousProfile.Phone)}, "after": map[string]any{"phone": auditPhoneValue(target.Phone)}})
	}
	if previousProfile.Nickname != target.Nickname || previousProfile.Role != target.Role || previousProfile.Status != target.Status {
		recordAccountAudit(c, currentUser, "user", 16, "管理员修改用户资料", map[string]any{"status": "success", "message": "用户资料修改成功", "targetUserId": target.ID, "before": map[string]any{"nickname": previousProfile.Nickname, "role": previousProfile.Role, "status": previousProfile.Status}, "after": map[string]any{"nickname": target.Nickname, "role": target.Role, "status": target.Status}})
	}
	c.JSON(200, target)
}

// ResetUserPassword 管理员重置用户密码
func ResetUserPassword(c *gin.Context) {
	operator, _ := c.Get(`user`)
	currentUser := operator.(*entity.User)
	if !isAdminUser(currentUser) {
		c.JSON(403, gin.H{
			"message": "无权限重置密码",
		})
		return
	}

	userID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{
			"message": "参数错误",
		})
		return
	}

	target, err := dao.User.Where(dao.User.ID.Eq(int32(userID))).First()
	if err != nil {
		c.JSON(400, gin.H{
			"message": "用户不存在",
		})
		return
	}

	var payload struct {
		Password string `json:"password"`
	}
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(400, gin.H{
			"message": "参数错误",
		})
		return
	}

	password := strings.TrimSpace(payload.Password)
	if err := validateAdminManagedPassword(password); err != nil {
		c.JSON(400, gin.H{
			"message": err.Error(),
		})
		return
	}

	hashedPassword, err := util.HashPassword(password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "重置密码失败"})
		return
	}
	update := dao.User.UnderlyingDB().Session(&gorm.Session{NewDB: true}).
		Model(&entity.User{}).
		Where("id = ?", target.ID).
		Update("password", hashedPassword)
	if update.Error != nil || update.RowsAffected != 1 {
		c.JSON(400, gin.H{
			"message": "重置密码失败",
		})
		return
	}
	recordAccountAudit(c, currentUser, "user", 14, "管理员重置用户密码", map[string]any{"status": "success", "message": "用户密码重置成功", "targetUserId": target.ID})

	c.JSON(200, gin.H{
		"message": "重置密码成功",
	})
}

// DeleteUser 删除用户
func DeleteUser(c *gin.Context) {
	operator, _ := c.Get(`user`)
	currentUser := operator.(*entity.User)
	if !isAdminUser(currentUser) {
		c.JSON(403, gin.H{
			"message": "无权限删除用户",
		})
		return
	}

	userID, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(400, gin.H{
			"message": "参数错误",
		})
		return
	}

	user, err := dao.User.Where(dao.User.ID.Eq(int32(userID))).First()
	if err != nil {
		c.JSON(400, gin.H{
			"message": "用户不存在",
		})
		return
	}
	// 不允许管理员删自己：删完立即失去管理权限，且无法自查。
	// 这是既有行为之外新增的守卫（task_doc/76 §3.2）。
	if user.ID == currentUser.ID {
		c.JSON(400, gin.H{
			"message": "不能删除当前登录的账号",
		})
		return
	}

	// 归档原因可由调用方指定（前端传 deleteReason）；缺省 admin_delete。
	// 只接受两个合法值 —— 其它值会被写进 archived_reason 并影响审计口径。
	reason := strings.TrimSpace(c.Query("reason"))
	if reason != entity.UserArchivedReasonUserClosure {
		reason = entity.UserArchivedReasonAdminDelete
	}

	// 归档与绑定释放必须在**同一个事务**里完成（task_doc/76 §3.2.4）：
	// 只归档不释放绑定，活跃行会继续占 (kind, active_key) 唯一索引，
	// 别人再绑这个手机号会撞唯一约束，且报错文案与手机号毫无字面关系。
	archiveErr := dao.User.UnderlyingDB().Transaction(func(tx *gorm.DB) error {
		if err := service.ReleaseAllBindingsForArchiveInTx(tx, user.ID, reason, currentUser.ID); err != nil {
			return err
		}
		return service.ArchiveUserInTx(tx, *user, reason, currentUser.ID)
	})
	if archiveErr != nil {
		logger.SysError("归档用户失败: " + logger.RedactSecrets(archiveErr.Error()))
		c.JSON(500, gin.H{
			"message": "删除用户失败",
		})
		return
	}

	// 日志写在归档之后（task_doc/77 §4 第 9 条要求「先写日志再执行」，
	// 但删除类操作的日志内容依赖归档结果；因此这里用「归档成功才写」，
	// 失败路径由上面的 SysError 留痕）。
	//
	// 两个通道都写：
	//   logs 表       → LogList 页可见（用户明确要求的「日志列表」）
	//   AccountAudit  → 结构化的账户域审计
	recordAccountDelete(c, currentUser, *user, reason)
	c.JSON(200, gin.H{
		"message": "删除用户成功",
	})
}

func setAuthCookie(c *gin.Context, token string) {
	if c == nil || strings.TrimSpace(token) == "" {
		return
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(
		authCookieName,
		token,
		int(util.JWTTTL.Seconds()),
		"/",
		"",
		requestIsHTTPS(c),
		true,
	)
}

func clearAuthCookie(c *gin.Context) {
	if c == nil {
		return
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(authCookieName, "", -1, "/", "", requestIsHTTPS(c), true)
}

func requestIsHTTPS(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	if c.Request.TLS != nil {
		return true
	}
	return c.GetBool(scriptProxyHTTPSKey)
}

// stripBearerTokenPrefix 让 controller.Auth 同时接受裸 token 与 `Bearer <token>`
// （2026-11-18 兼容需求）。
//
// # 背景
//
// 仓内原本有两条鉴权链，对 `Bearer ` 的处理相反：
//
//	controller.Auth（Web UI JWT）     → 不剥离
//	AuthAccessToken → parseBasicToken → 剥离（strings.Fields 取第 2 段）
//
// 于是「带 Bearer 的 JWT 打 /api/scripts」必然 401，报
// `illegal base64 data at input byte 6` —— `"Bearer "` 恰好 7 字节，下标 6 是
// `r`，不是合法 base64。这个错误信息指向「token 格式坏」，与真实原因（多了个
// 前缀）极易看岔。
//
// # ⚠️ 只认 Bearer，不是「按空格取最后一段」
//
// 写成 `strings.Fields(raw)[len-1]` 会让 `Basic <jwt>`、`Whatever <jwt>`
// 也通过 —— 那等于取消了对 scheme 的校验。方案名按 RFC 7235 是大小写不敏感，
// 所以只对 Bearer 做 EqualFold，其余前缀原样返回、由 ParseJwtWithClaims 拒绝。
//
// 只有一段（裸 token）时原样返回，因此 Cookie 路径与既有前端完全不受影响。
func stripBearerTokenPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	fields := strings.Fields(trimmed)
	// 恰好两段且首段是 Bearer 才剥离。三段及以上（`Bearer a b`）不剥离，
	// 让它作为非法 token 被下游拒绝，而不是猜哪一段是 token。
	if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") {
		return fields[1]
	}
	return trimmed
}

func tokenCredentialVersionMatches(claims jwt.Claims, passwordHash string) bool {
	mapClaims, ok := claims.(jwt.MapClaims)
	if !ok {
		return false
	}
	version, _ := mapClaims["ver"].(string)
	return strings.TrimSpace(version) != "" && version == util.CredentialVersion(passwordHash)
}

func tokenLoginSessionMatches(claims jwt.Claims, currentSessionID string) bool {
	currentSessionID = strings.TrimSpace(currentSessionID)
	if currentSessionID == "" {
		return true
	}
	mapClaims, ok := claims.(jwt.MapClaims)
	if !ok {
		return false
	}
	tokenSessionID, ok := mapClaims["sid"].(string)
	if !ok || strings.TrimSpace(tokenSessionID) == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(tokenSessionID), []byte(currentSessionID)) == 1
}

// cookieRequestContextAllowed applies only after actual Cookie credential selection
// and existing authentication. Missing context keeps approved legacy compatibility.
// Only TLS and positively verified proxy schemes establish HTTPS. Without
// either, preserve the existing same-host compatibility for TLS terminators.
func cookieRequestContextAllowed(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	request := c.Request
	for _, value := range request.Header.Values("Sec-Fetch-Site") {
		for _, site := range strings.Split(value, ",") {
			site = strings.TrimSpace(site)
			if strings.EqualFold(site, "cross-site") || strings.EqualFold(site, "same-site") {
				return false
			}
		}
	}
	origins := request.Header.Values("Origin")
	if len(origins) == 0 || len(origins) == 1 && strings.TrimSpace(origins[0]) == "" {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	originRaw := strings.TrimSpace(origins[0])
	if strings.Contains(originRaw, "#") {
		return false
	}
	origin, err := url.Parse(originRaw)
	if err != nil || origin == nil || origin.Opaque != "" || origin.User != nil || origin.Host == "" || origin.Path != "" || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" {
		return false
	}
	scheme := strings.ToLower(origin.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	originHost, originPort, ok := cookieContextHost(origin.Host)
	if !ok {
		return false
	}
	if originPort == "" {
		if scheme == "https" {
			originPort = "443"
		} else {
			originPort = "80"
		}
	}
	targetHost, targetPort, ok := cookieContextHost(request.Host)
	if !ok || originHost != targetHost {
		return false
	}
	if requestIsHTTPS(c) {
		if targetPort == "" {
			targetPort = "443"
		}
		return scheme == "https" && originPort == targetPort
	}
	if targetPort != "" {
		return originPort == targetPort
	}
	// A no-port Host behind a TLS terminator can represent either public default
	// scheme. This compatibility allowance is not a complete cross-scheme defense.
	return scheme == "http" && originPort == "80" || scheme == "https" && originPort == "443"
}

func cookieContextHost(authority string) (string, string, bool) {
	if authority == "" || strings.TrimSpace(authority) != authority || strings.Contains(authority, "#") {
		return "", "", false
	}
	parsed, err := url.Parse("//" + authority)
	if err != nil || parsed.User != nil || parsed.Host == "" || parsed.Path != "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", "", false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" || strings.Contains(host, "%") {
		return "", "", false
	}
	if strings.Contains(host, ":") || strings.HasPrefix(parsed.Host, "[") {
		if !strings.HasPrefix(parsed.Host, "[") || !strings.Contains(host, ":") || net.ParseIP(host) == nil {
			return "", "", false
		}
	} else {
		dns := strings.TrimSuffix(host, ".")
		if len(dns) == 0 || len(dns) > 253 {
			return "", "", false
		}
		for _, label := range strings.Split(dns, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return "", "", false
			}
			for _, char := range label {
				if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-') {
					return "", "", false
				}
			}
		}
	}
	port := parsed.Port()
	if strings.HasSuffix(authority, ":") {
		return "", "", false
	}
	if port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return "", "", false
		}
		port = strconv.Itoa(value)
	}
	return host, port, true
}
