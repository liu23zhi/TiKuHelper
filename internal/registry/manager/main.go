package manager

import (
	"fmt"
	"github.com/aliyun/aliyun-oss-go-sdk/oss"
	"github.com/itihey/tikuAdapter/configs"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

var defaultManager *Manager

// Manager 所有的组件都注册到这里
type Manager struct {
	db     *gorm.DB
	config configs.Config
	bucket *oss.Bucket
}

// RegistryManagerInterface manager interface
type RegistryManagerInterface interface {
	CloseManager() error
	GetDB() *gorm.DB
	GetConfig() configs.Config
}

// GetManager get manager
func GetManager() *Manager {
	return defaultManager
}

// CreateManager create manager
func CreateManager() (*Manager, error) {
	if err := logger.SetupGinLog(); err != nil {
		logger.SysError("文件日志初始化失败，继续输出控制台：" + err.Error())
	}
	config, err := registry.ConfigWithError()
	if err != nil {
		return nil, fmt.Errorf("load configuration: %w", err)
	}
	db, err := registry.RegisterDBWithError(config)
	if err != nil {
		return nil, fmt.Errorf("initialize database: %w", err)
	}
	if err := service.InitializeTicketAttachmentEncryptionWithDB(db); err != nil {
		return nil, fmt.Errorf("initialize ticket image encryption: %w", err)
	}
	if settings, err := service.GetSystemSettingDetailWithDB(db); err != nil {
		logger.SysWarn("读取日志大小设置失败，继续使用当前限制：" + err.Error())
	} else if err := logger.SetMaxTotalLogBytes(settings.MaxLogSizeBytes); err != nil {
		logger.SysWarn("应用日志大小设置失败，继续使用当前限制：" + err.Error())
	}
	if err := registry.InitializeSigningKeys(db); err != nil {
		return nil, err
	}
	if err := service.LoadSiteHosts(db); err != nil {
		return nil, err
	}

	defaultManager = &Manager{db: db, config: config}

	// 可选 注册oss
	if config.OSS.EndPoint != "" && config.OSS.AccessKeyID != "" && config.OSS.AccessKeySecret != "" && config.OSS.BucketName != "" {
		client, err := oss.New(config.OSS.EndPoint, config.OSS.AccessKeyID, config.OSS.AccessKeySecret)
		if err != nil {
			return nil, err
		}
		bucket, err := client.Bucket(config.OSS.BucketName)
		if err != nil {
			return nil, err
		}
		defaultManager.bucket = bucket
	}

	return defaultManager, nil
}

// CloseManager close manager
func (m Manager) CloseManager() error {
	return registry.CloseDB()
}

// GetDB get db
func (m Manager) GetDB() *gorm.DB {
	return m.db
}

// GetConfig get config
func (m Manager) GetConfig() configs.Config {
	return m.config
}

// GetBucket get bucket
func (m Manager) GetBucket() *oss.Bucket {
	return m.bucket
}
