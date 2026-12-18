// Package configs contains the resolved process settings. User-editable
// settings live in the business database and are never sourced from YAML.
package configs

type Config struct {
	Database DatabaseConfig
	OSS      OSSConfig
	SQPProxy SQPProxyConfig
}

type DatabaseConfig struct {
	Driver    string
	DSN       string
	Path      string
	MySQLPool MySQLPoolConfig
}

type MySQLPoolConfig struct {
	MaxOpenConns           int
	MaxIdleConns           int
	ConnMaxLifetimeSeconds int
	ConnMaxIdleTimeSeconds int
}

type OSSConfig struct {
	EndPoint        string
	AccessKeyID     string
	AccessKeySecret string
	BucketName      string
}

type SQPProxyConfig struct {
	Enabled        *bool
	TimeoutSeconds int
	MaxConcurrent  int
}
