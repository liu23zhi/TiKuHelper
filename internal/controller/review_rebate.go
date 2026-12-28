package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	// 注册 PNG/JPEG 解码器：image.DecodeConfig 只认已注册的格式。
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

// 评价返现控制器。
//
// 权限边界：
//   - /user/review-rebate/* 只要 Auth，但**永远只用当前登录账户**（不接受 userId 参数），
//     否则就是一个「提交别人评价、看别人提交」的越权面；
//   - /admin/review-rebate/* 走 Auth + middleware.RequireAdmin，handler 内再用
//     requireAdmin 兜一次（路由漏挂中间件时也不会漏权限）。
//
// 上传安全（照 upload_security.go / user_exam_tool.go 的写法）：
//   - 只接受 PNG/JPEG，≤ 5 MB；
//   - **服务端实际解码**（image.DecodeConfig）验证是真图片，不信 Content-Type，
//     也不信扩展名 —— 「改名成 .png 的文本」必须 400；
//   - 落 data/review-rebate/<claim 相关私有目录>，**不是公开静态目录**，
//     也不返回任何可直连的 URL（ScreenshotPath 是 json:"-"）。

const (
	// maxReviewRebateScreenshotBytes 是单张截图上限（16-*.md §1.1：≤5 MB）。
	maxReviewRebateScreenshotBytes = int64(5 << 20)
	// reviewRebateScreenshotDirName 是私有落盘目录（相对工作目录）。
	reviewRebateScreenshotDirName = "review-rebate"
	// maxReviewRebateClaimedStars 是用户自填星数上界。
	maxReviewRebateClaimedStars = 5
)

// reviewRebateDB 返回当前数据库句柄；未初始化时返回 nil（调用方负责降级）。
//
// 与 referralDB 同构：单测里没有 manager 时不能 panic。
var reviewRebateDB = func() *gorm.DB {
	if mg := manager.GetManager(); mg != nil {
		return mg.GetDB()
	}
	return nil
}

var errReviewRebateDBUnavailable = errors.New("数据库未初始化")

// requireReviewRebateDB 取一个带优先级的会话，并把「没有数据库」统一成一个错误。
func requireReviewRebateDB() (*gorm.DB, error) {
	return requireReviewRebateDBWithContext(context.Background())
}

func requireReviewRebateDBWithContext(ctx context.Context) (*gorm.DB, error) {
	db := reviewRebateDB()
	if db == nil {
		return nil, errReviewRebateDBUnavailable
	}
	return withDatabasePriority(db, ctx, dbqueue.PriorityLow), nil
}

// 便于测试替换（与 referral.go 的注入风格一致）。
var (
	loadReviewRebateProgramView = func(userID int32) (service.ReviewRebateProgramView, error) {
		db, err := requireReviewRebateDB()
		if err != nil {
			return service.ReviewRebateProgramView{}, err
		}
		return service.GetReviewRebateProgramViewWithDB(db, userID)
	}
	createReviewRebateClaim = func(input service.ReviewRebateClaimCreateInput) (entity.ReviewRebateClaim, error) {
		db, err := requireReviewRebateDB()
		if err != nil {
			return entity.ReviewRebateClaim{}, err
		}
		return service.CreateReviewRebateClaimWithDB(db, input)
	}
	listReviewRebateClaims = func(filter service.ReviewRebateClaimListQuery, page int, pageSize int) (service.ReviewRebateClaimListResult, error) {
		db, err := requireReviewRebateDB()
		if err != nil {
			return service.ReviewRebateClaimListResult{}, err
		}
		return service.ListReviewRebateClaimsWithDB(db, filter, page, pageSize)
	}
	scoreReviewRebateClaim = func(id int32) (entity.ReviewRebateClaim, error) {
		db, err := requireReviewRebateDB()
		if err != nil {
			return entity.ReviewRebateClaim{}, err
		}
		// 打分器按当前 AI 配置选择：配置可用 → 真实模型；不可用 → 占位实现（带 stub 标记）。
		// 这里**不缓存**实例：管理员刚在设置页配好模型，下一次点「重新打分」就该生效，
		// 缓存会让配置改动需要重启才起作用，是最容易误判成「配了没用」的坑。
		return service.ScoreReviewRebateClaimManuallyWithDB(db, id, service.NewReviewRebateScorerWithDB(db))
	}
	decideReviewRebateClaim = func(reviewer entity.User, id int32, approve bool, note, approvalSnapshot string) (entity.ReviewRebateClaim, error) {
		db, err := requireReviewRebateDB()
		if err != nil {
			return entity.ReviewRebateClaim{}, err
		}
		return service.DecideReviewRebateAdminClaimWithDB(db, reviewer, id, approve, note, approvalSnapshot)
	}
	listReviewRebatePrograms = func() ([]entity.ReviewRebateProgram, error) {
		db, err := requireReviewRebateDB()
		if err != nil {
			return nil, err
		}
		return service.ListReviewRebateProgramsWithDB(db)
	}
	createReviewRebateProgram = func(program entity.ReviewRebateProgram) (entity.ReviewRebateProgram, error) {
		db, err := requireReviewRebateDB()
		if err != nil {
			return entity.ReviewRebateProgram{}, err
		}
		return service.CreateReviewRebateProgramWithDB(db, program)
	}
	updateReviewRebateProgram = func(id int32, update service.ReviewRebateProgramUpdate) (entity.ReviewRebateProgram, error) {
		db, err := requireReviewRebateDB()
		if err != nil {
			return entity.ReviewRebateProgram{}, err
		}
		return service.UpdateReviewRebateProgramWithDB(db, id, update)
	}
	listReviewRebateRules = func(programID int32) ([]entity.ReviewRebateRule, error) {
		db, err := requireReviewRebateDB()
		if err != nil {
			return nil, err
		}
		return service.ListReviewRebateRulesWithDB(db, programID)
	}
	createReviewRebateRule = func(rule entity.ReviewRebateRule) (entity.ReviewRebateRule, error) {
		db, err := requireReviewRebateDB()
		if err != nil {
			return entity.ReviewRebateRule{}, err
		}
		return service.CreateReviewRebateRuleWithDB(db, rule)
	}
	updateReviewRebateRule = func(id int32, update service.ReviewRebateRuleUpdate) (entity.ReviewRebateRule, error) {
		db, err := requireReviewRebateDB()
		if err != nil {
			return entity.ReviewRebateRule{}, err
		}
		return service.UpdateReviewRebateRuleWithDB(db, id, update)
	}
	deleteReviewRebateRule = func(id int32, operator entity.User, reason, clientIP string) error {
		db, err := requireReviewRebateDB()
		if err != nil {
			return err
		}
		return deleteReviewRebateRuleWithSnapshot(db, id, operator, reason, clientIP)
	}
)

// ReviewRebateAvailability reports the state used by the user menu.
func ReviewRebateAvailability(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if _, ok := currentOperator(c); !ok {
		return
	}
	db, err := requireReviewRebateDBWithContext(databaseRequestContext(c))
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "无法确认评价返现状态"})
		return
	}
	enabled, err := service.ReviewRebateAvailabilityWithDB(db)
	if err != nil {
		logger.SysWarn("读取评价返现状态失败 requestId=" + c.GetString("transport_request_id"))
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "无法确认评价返现状态"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"enabled": enabled})
}

// ReviewRebateProgram 返回当前活动及本人的领取状态。
func ReviewRebateProgram(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	source := c.Query("source")
	var view service.ReviewRebateProgramView
	var err error
	if source == "" {
		view, err = loadReviewRebateProgramView(operator.ID)
	} else {
		if source == "active" {
			source = ""
		}
		var db *gorm.DB
		db, err = requireReviewRebateDB()
		if err == nil {
			view, err = service.GetReviewRebateStoreProgramViewWithDB(db, operator.ID, source)
		}
	}
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	c.JSON(http.StatusOK, view)
}

// CreateReviewRebateClaim 处理截图提交（multipart，字段名 file）。
//
// 字段：
//   - file（必填）：PNG/JPEG，≤ 5 MB，服务端解码校验；
//   - claimedStars（可选）：用户自填 1–5；
//   - claimedReviewUrl（可选）：评价链接。
//
// 按用户和内容摘要前缀归档，每条上传尝试使用独立的私有文件。
func CreateReviewRebateClaim(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	operator, ok := currentOperator(c)
	if !ok {
		return
	}

	form, err := c.MultipartForm()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请上传评价截图（multipart 字段名 file）"})
		return
	}
	defer func() {
		_ = form.RemoveAll()
	}()
	files := form.File["file"]
	if len(files) != 1 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请上传且仅上传一张评价截图"})
		return
	}
	header := files[0]
	if header.Size <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "评价截图内容为空"})
		return
	}
	if header.Size > maxReviewRebateScreenshotBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"message": "评价截图不能超过 5 MB"})
		return
	}

	data, err := readReviewRebateScreenshot(header)
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	// 服务端解码：**不信 Content-Type，也不信扩展名**。
	// 「改名成 .png 的文本」在这一步被拒（image.DecodeConfig 只认真实的格式头）。
	extension, err := reviewRebateScreenshotExtension(data)
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}

	claimedStars, err := parseReviewRebateClaimedStars(c.PostForm("claimedStars"))
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}

	program, err := loadActiveReviewRebateProgram(c.PostForm("source"))
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}

	digest := sha256.Sum256(data)
	digestHex := hex.EncodeToString(digest[:])
	relativePath, err := storeReviewRebateScreenshot(operator.ID, digestHex, extension, data)
	if err != nil {
		logger.SysError("评价返现截图落盘失败: " + logger.RedactSecrets(err.Error()))
		c.JSON(http.StatusInternalServerError, gin.H{"message": "评价截图保存失败，请稍后重试"})
		return
	}

	claim, err := createReviewRebateClaim(service.ReviewRebateClaimCreateInput{
		ProgramID:        program.ID,
		Source:           program.Source,
		UserID:           operator.ID,
		ScreenshotPath:   relativePath,
		ScreenshotSHA256: digestHex,
		ClaimedStars:     claimedStars,
		ClaimedReviewURL: reviewRebateClaimURLFromForm(c.PostForm("claimedReviewUrl"), c.PostForm("reviewUrl")),
	})
	if err != nil {
		// 清理失败的尝试。文件路径只属于本次上传。
		removeReviewRebateScreenshot(relativePath)
		writeReviewRebateError(c, err)
		return
	}

	recordAccountAudit(c, &operator, "review_rebate", 1, "提交评价返现", map[string]any{
		"claimId":   claim.ID,
		"programId": claim.ProgramID,
		"status":    claim.Status,
	})

	// 提交即评分（TODO.md §16.3）：入队失败不影响本次提交 —— claim 已经落库，
	// 管理端会看到一条「待评分」并可以手动触发。反过来把入队失败当提交失败，
	// 会让用户为一次已经成功的上传重传截图。
	if db, dbErr := requireReviewRebateDB(); dbErr == nil {
		if !service.EnqueueReviewRebateScore(db, claim.ID) {
			logger.SysWarn("评价返现评分队列已满，提交 " + strconv.Itoa(int(claim.ID)) + " 保持待评分")
		}
	}

	c.JSON(http.StatusCreated, gin.H{
		"id":        claim.ID,
		"programId": claim.ProgramID,
		"status":    claim.Status,
		"source":    claim.Source,
		// 明确告知边界：不声称能识别「这条评论就是这个人写的」。
		"authorshipVerified": false,
		"notice":             "已收到截图。系统只核验公开评价是否存在且内容一致，不做作者归属断言；结果由人工复核。",
	})
}

// MyReviewRebateClaims 返回本人的提交列表（分页）。
//
// **所有角色（含管理员）都只看自己的**：查询条件固定 `UserID = operator.ID`，
// 不因调用者是管理员而放开（45-*.md §8.4 / Q73-4）。管理员看全部走
// AdminReviewRebateClaims（独立管理页），那是另一个页面。
//
// 响应走 myReviewRebateClaimDTO：类型里没有 agentRationale，因此「管理员的
// 自己的提交也不含判断理由」是编译期就成立的，不依赖任何运行期清空动作。
func MyReviewRebateClaims(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	page, pageSize, ok := reviewRebatePagination(c)
	if !ok {
		return
	}
	result, err := listReviewRebateClaims(service.ReviewRebateClaimListQuery{
		UserID: operator.ID,
		Status: strings.TrimSpace(c.Query("status")),
	}, page, pageSize)
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	c.JSON(http.StatusOK, myReviewRebateClaimList{
		Data:     toMyReviewRebateClaimDTOs(result.Data),
		Total:    result.Total,
		Page:     result.Page,
		PageSize: result.PageSize,
	})
}

// RemindReviewRebateClaim sends an in-app ticket message for the member's own pending claim.
func RemindReviewRebateClaim(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	claimID, ok := parseReviewRebateID(c)
	if !ok {
		return
	}
	db, err := requireReviewRebateDB()
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	result, err := service.RemindReviewRebateClaimWithDB(db.WithContext(c.Request.Context()), operator.ID, claimID)
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

// AdminReviewRebatePrograms 返回全部活动（管理员）。
func AdminReviewRebatePrograms(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	if c.Query("includeAvailability") == "true" {
		db, err := requireReviewRebateDBWithContext(databaseRequestContext(c))
		if err != nil {
			writeAdminReviewRebateAvailabilityFailure(c, service.ReviewRebateAvailabilityDetails{
				Reason: service.ReviewRebateAvailabilityReadFailed, Stores: []service.ReviewRebateStoreAvailability{},
			})
			return
		}
		programs, availability, err := service.ListReviewRebateProgramsWithAvailabilityWithDB(db)
		if err != nil {
			logger.SysWarn("读取管理端评价返现状态失败 reason=" + availability.Reason + " requestId=" + c.GetString("transport_request_id"))
			if programs == nil {
				writeAdminReviewRebateAvailabilityFailure(c, availability)
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"data": programs, "availability": availability})
		return
	}
	programs, err := listReviewRebatePrograms()
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": programs})
}

func writeAdminReviewRebateAvailabilityFailure(c *gin.Context, availability service.ReviewRebateAvailabilityDetails) {
	message := "无法确认评价返现状态"
	if availability.Reason == service.ReviewRebateAvailabilitySchemaNotReady {
		message = "评价返现数据表未就绪"
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{"message": message, "availability": availability})
}

// AdminCreateReviewRebateProgram provides the first-use initialization path.
func AdminCreateReviewRebateProgram(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	var input struct {
		Name               string  `json:"name"`
		Source             string  `json:"source"`
		StoreURL           string  `json:"storeUrl"`
		ExtensionID        string  `json:"extensionId"`
		Enabled            bool    `json:"enabled"`
		MaxClaimsPerUser   int     `json:"maxClaimsPerUser"`
		MaxAmountPerUser   float64 `json:"maxAmountPerUser"`
		MinAgentConfidence float64 `json:"minAgentConfidence"`
		PolicyVersion      string  `json:"policyVersion"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请求体格式无效"})
		return
	}
	program, err := createReviewRebateProgram(entity.ReviewRebateProgram{
		Name: input.Name, Source: input.Source, StoreURL: input.StoreURL, ExtensionID: input.ExtensionID,
		Enabled: input.Enabled, MaxClaimsPerUser: input.MaxClaimsPerUser,
		MaxAmountPerUser: input.MaxAmountPerUser, MinAgentConfidence: input.MinAgentConfidence,
		PolicyVersion: input.PolicyVersion,
	})
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	recordAccountAudit(c, &operator, "review_rebate", 1, "创建评价返现活动", map[string]any{"programId": program.ID, "enabled": program.Enabled})
	c.JSON(http.StatusCreated, program)
}

// AdminUpdateReviewRebateProgram 部分更新活动配置（管理员）。
//
// 指针语义：请求体里没有出现的字段 = 保持现值（与系统设置的约定一致）。
func AdminUpdateReviewRebateProgram(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	id, ok := parseReviewRebateID(c)
	if !ok {
		return
	}
	var input struct {
		Name               *string  `json:"name"`
		StoreURL           *string  `json:"storeUrl"`
		ExtensionID        *string  `json:"extensionId"`
		Enabled            *bool    `json:"enabled"`
		MaxClaimsPerUser   *int     `json:"maxClaimsPerUser"`
		MaxAmountPerUser   *float64 `json:"maxAmountPerUser"`
		MinAgentConfidence *float64 `json:"minAgentConfidence"`
		TutorialVersionID  *int32   `json:"tutorialVersionId"`
		PolicyVersion      *string  `json:"policyVersion"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请求体格式无效"})
		return
	}
	program, err := updateReviewRebateProgram(id, service.ReviewRebateProgramUpdate{
		Name:               input.Name,
		StoreURL:           input.StoreURL,
		ExtensionID:        input.ExtensionID,
		Enabled:            input.Enabled,
		MaxClaimsPerUser:   input.MaxClaimsPerUser,
		MaxAmountPerUser:   input.MaxAmountPerUser,
		MinAgentConfidence: input.MinAgentConfidence,
		TutorialVersionID:  input.TutorialVersionID,
		PolicyVersion:      input.PolicyVersion,
	})
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	recordAccountAudit(c, &operator, "review_rebate", 2, "更新评价返现活动", map[string]any{
		"programId": program.ID,
		"enabled":   program.Enabled,
	})
	c.JSON(http.StatusOK, program)
}

// AdminReviewRebateNotifySettings 返回待人工通知的独立配置（管理员）。
//
// 响应里的 webhookUrl 恒为空串：它是带凭据的地址，前端只需知道「配没配」和掩码。
func AdminReviewRebateNotifySettings(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireReviewRebateDB()
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	settings, err := service.GetReviewRebateNotifySettingsWithDB(db)
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	c.JSON(http.StatusOK, settings)
}

// AdminUpdateReviewRebateNotifySettings 保存待人工通知配置（管理员）。
func AdminUpdateReviewRebateNotifySettings(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	var input service.UpdateReviewRebateNotifySettingsInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请求体格式无效"})
		return
	}
	db, err := requireReviewRebateDB()
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	settings, err := service.UpdateReviewRebateNotifySettingsWithDB(db, input)
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	recordAccountAudit(c, &operator, "review_rebate", 5, "更新评价返现待人工通知配置", map[string]any{
		"enabled": settings.Enabled,
	})
	c.JSON(http.StatusOK, settings)
}

// AdminReviewRebateRules 返回规则表（管理员，programId 可选筛选）。
func AdminReviewRebateRules(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	programID, err := parseOptionalPositiveInt32(c.Query("programId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "筛选参数格式无效"})
		return
	}
	rules, err := listReviewRebateRules(programID)
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rules})
}

// AdminCreateReviewRebateRule 新建规则（管理员）。
func AdminCreateReviewRebateRule(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	var input struct {
		ProgramID       int32   `json:"programId"`
		MinStars        int     `json:"minStars"`
		MaxStars        int     `json:"maxStars"`
		MinContentScore int     `json:"minContentScore"`
		MaxContentScore int     `json:"maxContentScore"`
		Amount          float64 `json:"amount"`
		Priority        int     `json:"priority"`
		Enabled         *bool   `json:"enabled"`
		Remark          string  `json:"remark"`
		// Action / RejectReason 必须显式绑定：漏了它们，请求里的动作会被静默丢弃，
		// 服务层把空动作规范成 manual —— 界面显示「自动批准」而实际仍在等人工。
		Action       string `json:"action"`
		RejectReason string `json:"rejectReason"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请求体格式无效"})
		return
	}
	// 缺省 enabled = true：新建规则不写 enabled 时应该是「立刻生效」，
	// 否则运营配完发现不生效还得回头改一次。
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	rule, err := createReviewRebateRule(entity.ReviewRebateRule{
		ProgramID:       input.ProgramID,
		MinStars:        input.MinStars,
		MaxStars:        input.MaxStars,
		MinContentScore: input.MinContentScore,
		MaxContentScore: input.MaxContentScore,
		Amount:          input.Amount,
		Priority:        input.Priority,
		Enabled:         enabled,
		Remark:          input.Remark,
		Action:          input.Action,
		RejectReason:    input.RejectReason,
	})
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	recordAccountAudit(c, &operator, "review_rebate", 3, "新建评价返现规则", map[string]any{
		"ruleId": rule.ID,
		"amount": rule.Amount,
	})
	c.JSON(http.StatusCreated, rule)
}

// AdminUpdateReviewRebateRule 部分更新规则（管理员）。
func AdminUpdateReviewRebateRule(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	id, ok := parseReviewRebateID(c)
	if !ok {
		return
	}
	var input struct {
		ProgramID       *int32   `json:"programId"`
		MinStars        *int     `json:"minStars"`
		MaxStars        *int     `json:"maxStars"`
		MinContentScore *int     `json:"minContentScore"`
		MaxContentScore *int     `json:"maxContentScore"`
		Amount          *float64 `json:"amount"`
		Priority        *int     `json:"priority"`
		Enabled         *bool    `json:"enabled"`
		Remark          *string  `json:"remark"`
		Action          *string  `json:"action"`
		RejectReason    *string  `json:"rejectReason"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请求体格式无效"})
		return
	}
	rule, err := updateReviewRebateRule(id, service.ReviewRebateRuleUpdate{
		ProgramID:       input.ProgramID,
		MinStars:        input.MinStars,
		MaxStars:        input.MaxStars,
		MinContentScore: input.MinContentScore,
		MaxContentScore: input.MaxContentScore,
		Amount:          input.Amount,
		Priority:        input.Priority,
		Enabled:         input.Enabled,
		Remark:          input.Remark,
		Action:          input.Action,
		RejectReason:    input.RejectReason,
	})
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	c.JSON(http.StatusOK, rule)
}

// AdminDeleteReviewRebateRule 删除规则（管理员）。
//
// 物理删除 + 删除前完整快照（同事务），`?reason=` 必填。见 rule_audit.go：
// 「查 → 同事务写快照 → 物理删除」——顺序不可颠倒，删完就查不到快照了。
func AdminDeleteReviewRebateRule(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	id, ok := parseReviewRebateID(c)
	if !ok {
		return
	}
	reason, ok := requireRuleDeleteReason(c)
	if !ok {
		return
	}
	if err := deleteReviewRebateRule(id, operator, reason, c.ClientIP()); err != nil {
		writeReviewRebateError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "ok"})
}

// AdminReviewRebateClaims 返回全部提交单（管理员独立管理页，分页 + 筛选）。
//
// 这是唯一能看到**全站**提交与 agentRationale 的入口（45-*.md §8.4）。
// 与「我的提交」是两个不同的页面、两套不同的 DTO：
//   - 这里响应 adminReviewRebateClaimDTO，agentRationale 是**正式字段**，
//     不再靠 AdminView 把值塞进同一个结构体（那种写法要求调用方记得清空，
//     漏了不会有任何报错）；
//   - 「我的提交」响应 myReviewRebateClaimDTO，类型里没有该字段。
//
// 筛选：programId / userId / status / 创建时间范围（createdFrom、createdTo）。
func AdminReviewRebateClaims(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	page, pageSize, ok := reviewRebatePagination(c)
	if !ok {
		return
	}
	programID, err := parseOptionalPositiveInt32(c.Query("programId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "筛选参数格式无效"})
		return
	}
	userID, err := parseOptionalPositiveInt32(c.Query("userId"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "筛选参数格式无效"})
		return
	}
	// 上界用 endOfDay=true：日期形态会加到次日零点，与 service 侧的开区间
	// 上界（<）配合，使「查 11-10 当天」覆盖整天而不是只有零点那一刻。
	createdFrom, err := parseListFilterTime(c.Query("createdFrom"), false)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "筛选参数格式无效"})
		return
	}
	createdTo, err := parseListFilterTime(c.Query("createdTo"), true)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "筛选参数格式无效"})
		return
	}
	if err := validateListFilterTimeRange(createdFrom, createdTo, "提交时间"); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	result, err := listReviewRebateClaims(service.ReviewRebateClaimListQuery{
		ProgramID: programID,
		UserID:    userID,
		Status:    strings.TrimSpace(c.Query("status")),
		// 管理员列表要拿到打分理由：复核人判断「该不该批准」靠的就是这句解释。
		AdminView:   true,
		CreatedFrom: createdFrom,
		CreatedTo:   createdTo,
	}, page, pageSize)
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	c.JSON(http.StatusOK, adminReviewRebateClaimList{
		Data:     toAdminReviewRebateClaimDTOs(result.Data),
		Total:    result.Total,
		Page:     result.Page,
		PageSize: result.PageSize,
	})
}

// AdminDecideReviewRebateClaim 批准/拒绝一条提交单（管理员）。
//
// 请求体：{"action":"approve"|"reject","note":"...","approvalSnapshot":"..."}
// 批准时在**同一事务**内写 award + 累加钱包 + 写账单；claim_id 唯一索引防重复发放。
func AdminDecideReviewRebateClaim(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	id, ok := parseReviewRebateID(c)
	if !ok {
		return
	}
	var input struct {
		Action string `json:"action"`
		// Decision 是 action 的兼容别名。
		//
		// 前端已上线的调用把结论放在 `decision`（approve/reject），后端契约文档里叫 `action`。
		// 只认一个名字的结果是：另一方发来的请求永远 400「action 只能是 approve 或 reject」，
		// 而这种 400 看起来像「参数校验」，最容易被当成前端传错了事。
		// 两个名字都收，规范名 `action` 优先。
		Decision         string `json:"decision"`
		Note             string `json:"note"`
		ApprovalSnapshot string `json:"approvalSnapshot"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请求体格式无效"})
		return
	}
	action := strings.ToLower(strings.TrimSpace(input.Action))
	if action == "" {
		action = strings.ToLower(strings.TrimSpace(input.Decision))
	}
	if action != "approve" && action != "reject" {
		c.JSON(http.StatusBadRequest, gin.H{"message": "action 只能是 approve 或 reject"})
		return
	}
	claim, err := decideReviewRebateClaim(operator, id, action == "approve", input.Note, strings.TrimSpace(input.ApprovalSnapshot))
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	recordAccountAudit(c, &operator, "review_rebate", 4, "复核评价返现", map[string]any{
		"claimId": claim.ID,
		"action":  action,
		"status":  claim.Status,
		"amount":  claim.AwardAmount,
	})
	c.JSON(http.StatusOK, claim)
}

// AdminScoreReviewRebateClaim 由管理员启动尚无结果的评分，或重试失败的评分。
// 并发占用、已有评分及人工结案均由服务层拒绝，不执行发放。
func AdminScoreReviewRebateClaim(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	id, ok := parseReviewRebateID(c)
	if !ok {
		return
	}
	claim, err := scoreReviewRebateClaim(id)
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	c.JSON(http.StatusOK, claim)
}

// AdminReviewRebateScreenshot 把某条提交的截图回给管理员（鉴权代理，不是公开静态文件）。
//
// 为什么需要它：截图落在 data/review-rebate/... 私有目录（0700/0600），**没有任何
// 可直连的 URL** —— 这是上传入口刻意做的安全选择（截图里有用户账号信息，
// 不能让人靠猜路径读到别人的图）。但管理员复核必须能看图，否则「人工复核」
// 就是让人闭着眼点批准。
//
// 因此这里提供一个经 Auth + RequireAdmin 的读取入口：
//   - 权限：只管理员；不区分归属（管理员本来就要看全部单子）；
//   - 路径：由 claim.ScreenshotPath 拼出，service 侧已挡绝对路径与 `..`；
//   - 响应：inline 图片流 + no-store，不带文件名猜测面（Content-Disposition 不含原文件名）。
func AdminReviewRebateScreenshot(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	id, ok := parseReviewRebateID(c)
	if !ok {
		return
	}
	db, err := requireReviewRebateDB()
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	claim, err := service.GetReviewRebateClaimWithDB(db, id)
	if err != nil {
		writeReviewRebateError(c, err)
		return
	}
	absolute, err := service.ReviewRebateScreenshotAbsolutePath(claim.ScreenshotPath)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"message": "该提交没有可查看的截图"})
		return
	}
	info, statErr := os.Stat(absolute)
	if statErr != nil || info.IsDir() || info.Size() <= 0 {
		c.JSON(http.StatusNotFound, gin.H{"message": "截图文件已不存在"})
		return
	}
	contentType, extErr := reviewRebateScreenshotContentType(absolute)
	if extErr != nil {
		// 落盘时已解码校验过；这里解不出来说明文件被替换/损坏，不回显内容。
		logger.SysError("评价返现截图读取失败: " + logger.RedactSecrets(extErr.Error()))
		c.JSON(http.StatusUnprocessableEntity, gin.H{"message": "截图文件已损坏"})
		return
	}
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", "inline")
	c.Header("X-Content-Type-Options", "nosniff")
	c.File(absolute)
}

// reviewRebateScreenshotContentType 由文件头判断类型（不信扩展名）。
func reviewRebateScreenshotContentType(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	head := make([]byte, 512)
	read, err := io.ReadFull(file, head)
	if err != nil && read == 0 {
		return "", err
	}
	detected := http.DetectContentType(head[:read])
	switch detected {
	case "image/png", "image/jpeg":
		return detected, nil
	default:
		return "", fmt.Errorf("非 PNG/JPEG 内容: %s", detected)
	}
}

// loadActiveReviewRebateProgram 取当前生效活动（提交时用来填 ProgramID）。
func loadActiveReviewRebateProgram(source string) (entity.ReviewRebateProgram, error) {
	db, err := requireReviewRebateDB()
	if err != nil {
		return entity.ReviewRebateProgram{}, err
	}
	return service.GetReviewRebateStoreProgramWithDB(db, source)
}

// readReviewRebateScreenshot 读取上传内容，同时把大小上限作为硬闸再核一次。
func readReviewRebateScreenshot(header *multipart.FileHeader) ([]byte, error) {
	source, err := header.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: 上传文件无法读取", service.ErrReviewRebateInvalidInput)
	}
	defer source.Close()
	data, err := io.ReadAll(io.LimitReader(source, maxReviewRebateScreenshotBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: 上传文件读取失败", service.ErrReviewRebateInvalidInput)
	}
	if int64(len(data)) > maxReviewRebateScreenshotBytes {
		return nil, service.ErrReviewRebateScreenshotTooLarge
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: 上传文件为空", service.ErrReviewRebateInvalidInput)
	}
	return data, nil
}

// reviewRebateScreenshotExtension 用 image.DecodeConfig 真的解一次图，返回落盘扩展名。
//
// 只接受 PNG/JPEG：其它格式（GIF/WebP/SVG）一律拒绝。
// SVG 尤其不能收 —— 它是可执行文档，任何「当图片存起来再回显」的路径都是 XSS 面。
func reviewRebateScreenshotExtension(data []byte) (string, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", service.ErrReviewRebateScreenshotInvalid
	}
	if config.Width <= 0 || config.Height <= 0 {
		return "", service.ErrReviewRebateScreenshotInvalid
	}
	switch strings.ToLower(format) {
	case "png":
		return "png", nil
	case "jpeg":
		return "jpg", nil
	default:
		return "", service.ErrReviewRebateScreenshotInvalid
	}
}

// storeReviewRebateScreenshot 把截图落到私有目录并返回相对路径。
//
// 权限：目录 0700、文件 0600 —— 截图里有用户账号信息，不能让同机其他进程顺手读到。
func storeReviewRebateScreenshot(userID int32, digestHex string, extension string, data []byte) (string, error) {
	if userID <= 0 || len(digestHex) < 4 {
		return "", errors.New("评价返现截图参数无效")
	}
	relativeDir := filepath.Join(reviewRebateScreenshotDirName,
		strconv.FormatInt(int64(userID), 10), digestHex[:2])
	absoluteDir := filepath.Join("data", relativeDir)
	if err := os.MkdirAll(absoluteDir, 0o700); err != nil {
		return "", err
	}
	upload, err := os.CreateTemp(absoluteDir, digestHex+"-*."+extension)
	if err != nil {
		return "", err
	}
	path := upload.Name()
	_, writeErr := upload.Write(data)
	if err := errors.Join(writeErr, upload.Close()); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return filepath.Join(relativeDir, filepath.Base(path)), nil
}

// removeReviewRebateScreenshot 删除一张截图（落账失败时的补偿）。
//
// 失败只记日志：文件残留是**可用性可接受**的降级（最多占磁盘），
// 清理失败不该让用户看到 500。
func removeReviewRebateScreenshot(relativePath string) {
	trimmed := strings.TrimSpace(relativePath)
	if trimmed == "" {
		return
	}
	// 只允许删 data/review-rebate 下的东西：拼接前先把 .. 挡掉，
	// 避免任何形式的路径穿透（这里虽然是内部生成的路径，仍按不可信输入处理）。
	cleaned := filepath.Clean(trimmed)
	if strings.HasPrefix(cleaned, "..") || filepath.IsAbs(cleaned) {
		return
	}
	if !strings.HasPrefix(cleaned, reviewRebateScreenshotDirName+string(filepath.Separator)) {
		return
	}
	if err := os.Remove(filepath.Join("data", cleaned)); err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.SysError("评价返现截图清理失败: " + logger.RedactSecrets(err.Error()))
	}
}

// reviewRebatePagination 解析分页参数。
func reviewRebatePagination(c *gin.Context) (int, int, bool) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "20"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	return page, pageSize, true
}

// parseReviewRebateID 解析 :id 路径参数。
func parseReviewRebateID(c *gin.Context) (int32, bool) {
	value, err := strconv.ParseInt(c.Param("id"), 10, 32)
	if err != nil || value <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数 id 无效"})
		return 0, false
	}
	return int32(value), true
}

// parseReviewRebateClaimedStars 解析用户自填星数：空 = 未填（0）。
func parseReviewRebateClaimedStars(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil {
		return 0, fmt.Errorf("%w: 星数必须是整数", service.ErrReviewRebateInvalidInput)
	}
	if value < 0 || value > maxReviewRebateClaimedStars {
		return 0, fmt.Errorf("%w: 星数必须在 0–%d", service.ErrReviewRebateInvalidInput, maxReviewRebateClaimedStars)
	}
	return value, nil
}

// reviewRebateClaimURLFromForm 取评价链接，同时接受 claimedReviewUrl 与 reviewUrl 两个字段名。
//
// 为什么两个都收：实体字段叫 ClaimedReviewURL（json/DB 都是 claimedReviewUrl，
// 因为要能区分"用户声称的链接"与将来可能存在的"系统抓到的链接"），
// 而前端已经上线的提交函数用的是 `reviewUrl`。两边都在正常语义内，
// 与其为了改一个字段名去动已合并的前端 pages，不如在后端把两个名字都认下来
// —— 少一次回归面，也不会出现「前端填了链接、后端静默丢掉」这种最难查的错。
//
// 优先级：claimedReviewUrl > reviewUrl（前者是规范名）。两个都传且不一致时按规范名取。
func reviewRebateClaimURLFromForm(claimedReviewURL, legacyReviewURL string) string {
	if trimmed := strings.TrimSpace(claimedReviewURL); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(legacyReviewURL)
}

// writeReviewRebateError 把服务层哨兵错误翻成 HTTP 状态码。
func writeReviewRebateError(c *gin.Context, err error) {
	status := http.StatusInternalServerError
	message := "操作评价返现失败"
	switch {
	case errors.Is(err, service.ErrReviewRebateDisabled):
		status = http.StatusBadRequest
		message = err.Error()
	case errors.Is(err, service.ErrReviewRebateSchemaUnavailable):
		status = http.StatusServiceUnavailable
		message = "评价返现暂不可用，请稍后再试"
	case errors.Is(err, service.ErrReviewRebateProgramNotFound), errors.Is(err, service.ErrReviewRebateClaimNotFound),
		errors.Is(err, service.ErrReviewRebateRuleNotFound):
		// 活动不存在对用户来说等于「没开」，用 404 更准确。
		status = http.StatusNotFound
		message = err.Error()
	case errors.Is(err, service.ErrReviewRebateDuplicate):
		status = http.StatusConflict
		message = err.Error()
	case errors.Is(err, service.ErrReviewRebateStorePending):
		// 同一商店已有在途提交（2026-12-06 用户定）：409 + 明确文案，
		// 让用户知道下一步是「等审核」，不是「换张图再试」。
		status = http.StatusConflict
		message = err.Error()
	case errors.Is(err, service.ErrReviewRebateLimitReached):
		status = http.StatusConflict
		message = err.Error()
	case errors.Is(err, service.ErrReviewRebateClaimState):
		status = http.StatusConflict
		message = err.Error()
	case errors.Is(err, service.ErrReviewRebateNoRuleMatched):
		status = http.StatusOK
		message = err.Error()
	case errors.Is(err, service.ErrReviewRebateScreenshotTooLarge):
		status = http.StatusRequestEntityTooLarge
		message = "评价截图不能超过 5 MB"
	case errors.Is(err, service.ErrReviewRebateScreenshotInvalid):
		status = http.StatusBadRequest
		message = "只接受真实的 PNG/JPEG 图片（服务端已解码校验）"
	case errors.Is(err, service.ErrReviewRebateScoringFailed):
		// 自动打分失败是**上游/模型侧问题**，不是用户输入问题：502 让管理端知道
		// 「可以重试」，且 claim 仍停在 submitted（分数与金额都没写），
		// 不会出现「打分失败却已有一份看似及格的分数」。
		status = http.StatusBadGateway
		message = "自动打分暂不可用，该提交仍待处理；可稍后重试或直接人工判断"
	case errors.Is(err, service.ErrReviewRebateInvalidInput),
		errors.Is(err, service.ErrReviewRebateReviewerInvalid),
		errors.Is(err, service.ErrInvalidReviewRebateAmount),
		errors.Is(err, service.ErrInvalidReviewRebateConfidence),
		errors.Is(err, service.ErrInvalidReviewRebateMaxClaims):
		status = http.StatusBadRequest
		message = err.Error()
	case errors.Is(err, service.ErrInvalidTicketWecomWebhook):
		// 这是**用户输入**问题（地址填错/不是群机器人），必须 400：
		// 500 会让界面只能显示「保存失败」，运营分不清该改配置还是等服务恢复。
		status = http.StatusBadRequest
		message = "企业微信 Webhook 必须是 HTTPS 群机器人地址（含 key 参数）"
	case errors.Is(err, errReviewRebateDBUnavailable):
		status = http.StatusServiceUnavailable
		message = "服务暂不可用"
	case errors.Is(err, gorm.ErrRecordNotFound):
		status = http.StatusNotFound
		message = service.ErrReviewRebateClaimNotFound.Error()
	}
	if status >= http.StatusInternalServerError {
		logger.SysError("评价返现操作失败: " + logger.RedactSecrets(err.Error()))
	}
	c.JSON(status, gin.H{"message": message})
}
