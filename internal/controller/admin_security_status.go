package controller

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// securityStatusDB 返回当前数据库句柄；未初始化时返回 nil（调用方降级）。
// 与 blacklistAdminDB / referralDB 同构：单测里没有 manager 时不能 panic。
var securityStatusDB = func() *gorm.DB {
	if mg := manager.GetManager(); mg != nil {
		return mg.GetDB()
	}
	return nil
}

const defaultAdminPassword = util.FactoryAdminPassword

// AdminSecurityStatus 保留既有管理接口，只读查询管理员是否在使用默认密码；
// 这个状态不限制启动或登录，WebUI 可通过 prompt=1 查询一次性提示。
//
//	GET /adapter-service/admin/security-status   （Auth + RequireAdmin）
//
// 响应：
//
//	{
//	  "defaultAdminCredential": true,   // 当前管理员仍用默认密码 123456
//	  "defaultAdminUserId": 1           // 固定 1；字段存在是为了让前端文案能指名
//	}
//
// 降级：数据库未初始化时返回 200 + defaultAdminCredential=false。
// 不返回 5xx —— 一个「查不到安全状态」的接口把整个管理台首页弄红，
// 代价远大于收益；真正的异常由日志记录。
func AdminSecurityStatus(c *gin.Context) {
	response := gin.H{
		"defaultAdminCredential": false,
		"defaultAdminUserId":     1,
	}
	db := securityStatusDB()
	if db == nil {
		logger.SysWarn("admin security status: database not initialized; reporting no warning")
		c.JSON(http.StatusOK, response)
		return
	}
	if !db.Migrator().HasTable(entity.TableNameUser) {
		c.JSON(http.StatusOK, response)
		return
	}
	var row struct{ Password string }
	err := db.Table(entity.TableNameUser).Select("password").Where("id = ?", 1).Take(&row).Error
	if err != nil {
		if err != gorm.ErrRecordNotFound {
			// 只记日志，不把错误细节回给前端（可能含 SQL/DSN 片段）。
			logger.SysWarn("admin security status: read admin credential failed: " + err.Error())
		}
		c.JSON(http.StatusOK, response)
		return
	}
	if row.Password != "" {
		if matched, _ := util.VerifyPassword(row.Password, defaultAdminPassword); matched {
			response["defaultAdminCredential"] = true
			if c.Query("prompt") == "1" {
				var n int64
				if err := db.Model(&entity.SystemSetting{}).Where(map[string]any{"key": adminPasswordPromptSetting}).Count(&n).Error; err != nil || n != 0 {
					response["defaultAdminCredential"] = false
				}
			}
		}
	}
	c.JSON(http.StatusOK, response)
}

const adminPasswordPromptSetting = "admin_password_prompt_seen"

func InitialAdminPassword(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	current, ok := currentOperator(c)
	if !ok {
		return
	}
	if current.ID != 1 || !isAdminUser(&current) {
		c.Status(http.StatusForbidden)
		return
	}
	var input struct {
		Skip     bool   `json:"skip"`
		Password string `json:"password"`
	}
	if c.ShouldBindJSON(&input) != nil || (input.Skip && input.Password != "") {
		c.JSON(400, gin.H{"message": "参数无效"})
		return
	}
	var hash string
	if !input.Skip {
		// Login verifies the exact submitted bytes, including any surrounding whitespace.
		password := input.Password
		if validateAdminManagedPassword(password) != nil || util.ValidateBcryptPasswordBytes(password) != nil || util.IsPublicAdminSetupPassword(password) {
			c.JSON(400, gin.H{"message": "请输入不同于初始密码的新密码，最多 72 字节"})
			return
		}
		var err error
		hash, err = util.HashPassword(password)
		if err != nil {
			c.Status(500)
			return
		}
	}
	db := securityStatusDB()
	if db == nil {
		c.Status(503)
		return
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		var admin entity.User
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&admin, 1).Error; e != nil {
			return e
		}
		if same, _ := util.VerifyPassword(admin.Password, defaultAdminPassword); !same || admin.Password != current.Password || admin.LoginSessionID != current.LoginSessionID || !isAdminUser(&admin) {
			return gorm.ErrRecordNotFound
		}
		if !input.Skip {
			res := tx.Model(&entity.User{}).Where("id=? AND password=?", 1, admin.Password).Update("password", hash)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
			if err := service.RevokeUserLoginSessionWithDB(tx, admin.ID, admin.LoginSessionID); err != nil {
				return err
			}
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entity.SystemSetting{Key: adminPasswordPromptSetting, Value: "true", Remark: "内置管理员已处理首次密码提醒"}).Error
	})
	if err != nil {
		c.JSON(409, gin.H{"message": "账号状态已变更，请刷新重试"})
		return
	}
	if !input.Skip {
		clearAuthCookie(c)
		recordAccountAudit(c, &current, "user", 14, "内置管理员修改初始密码", map[string]any{"status": "success"})
	}
	c.JSON(200, gin.H{"changed": !input.Skip})
}
