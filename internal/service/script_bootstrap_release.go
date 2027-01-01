package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ScriptBootstrapReleaseKey     = "script_bootstrap_releases_v1"
	DefaultBootstrapVersion       = "1.0.0"
	MaxBootstrapArtifactBytes     = 16 << 20
	BootstrapDownloadsPublicRoute = "/downloads/tiku-bootstrap/windows"
)

var (
	bootstrapVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?$`)
	bootstrapSHA256Pattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	bootstrapFilePattern    = regexp.MustCompile(`^TikuBootstrap-(x64|x86)\.(exe|msi)$`)

	ErrBootstrapReleaseInvalid  = errors.New("TikuBootstrap 发布配置无效")
	ErrBootstrapArtifactInvalid = errors.New("TikuBootstrap 安装包文件或参数无效")
	ErrBootstrapArtifactMissing = errors.New("指定的 TikuBootstrap 文件不存在")
)

type BootstrapArchArtifact struct {
	Version  string `json:"version"`
	Filename string `json:"filename"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	URLPath  string `json:"urlPath"`
}

type BootstrapReleaseCatalog struct {
	Version      string                 `json:"version"`
	Channel      string                 `json:"channel"`
	MinVersion   string                 `json:"minVersion,omitempty"`
	PublishedAt  string                 `json:"publishedAt,omitempty"`
	X64          *BootstrapArchArtifact `json:"x64,omitempty"`
	X86          *BootstrapArchArtifact `json:"x86,omitempty"`
	ManifestJSON string                 `json:"manifestJson,omitempty"`
	ManifestSig  string                 `json:"manifestSig,omitempty"`
	Notes        string                 `json:"notes,omitempty"`
}

// BootstrapDownloadRoot returns the local storage directory for TikuBootstrap
// static artifacts served at /downloads/tiku-bootstrap/windows/...
func BootstrapDownloadRoot() string {
	if custom := strings.TrimSpace(os.Getenv("TIKU_BOOTSTRAP_DOWNLOAD_DIR")); custom != "" {
		return custom
	}
	return filepath.Join("data", "tiku-bootstrap", "windows")
}

func DefaultBootstrapReleaseCatalog() BootstrapReleaseCatalog {
	return BootstrapReleaseCatalog{
		Version: DefaultBootstrapVersion,
		Channel: "stable",
		X64: &BootstrapArchArtifact{
			Version:  DefaultBootstrapVersion,
			Filename: "TikuBootstrap-x64.exe",
			URLPath:  fmt.Sprintf("%s/x64/%s/TikuBootstrap-x64.exe", BootstrapDownloadsPublicRoute, DefaultBootstrapVersion),
		},
		X86: &BootstrapArchArtifact{
			Version:  DefaultBootstrapVersion,
			Filename: "TikuBootstrap-x86.exe",
			URLPath:  fmt.Sprintf("%s/x86/%s/TikuBootstrap-x86.exe", BootstrapDownloadsPublicRoute, DefaultBootstrapVersion),
		},
	}
}

func GetBootstrapReleaseCatalogWithDB(db *gorm.DB) (BootstrapReleaseCatalog, error) {
	cat := DefaultBootstrapReleaseCatalog()
	if db == nil {
		return cat, nil
	}
	var row entity.SystemSetting
	err := db.Session(&gorm.Session{NewDB: true}).
		Where(&entity.SystemSetting{Key: ScriptBootstrapReleaseKey}).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return cat, nil
	}
	if err != nil {
		return cat, err
	}
	var stored BootstrapReleaseCatalog
	if json.Unmarshal([]byte(row.Value), &stored) != nil {
		return cat, nil
	}
	if strings.TrimSpace(stored.Version) == "" {
		stored.Version = DefaultBootstrapVersion
	}
	if strings.TrimSpace(stored.Channel) == "" {
		stored.Channel = "stable"
	}
	if stored.X64 == nil {
		stored.X64 = &BootstrapArchArtifact{
			Version:  stored.Version,
			Filename: "TikuBootstrap-x64.exe",
			URLPath:  fmt.Sprintf("%s/x64/%s/TikuBootstrap-x64.exe", BootstrapDownloadsPublicRoute, stored.Version),
		}
	}
	if stored.X86 == nil {
		stored.X86 = &BootstrapArchArtifact{
			Version:  stored.Version,
			Filename: "TikuBootstrap-x86.exe",
			URLPath:  fmt.Sprintf("%s/x86/%s/TikuBootstrap-x86.exe", BootstrapDownloadsPublicRoute, stored.Version),
		}
	}
	return stored, nil
}

func normalizeBootstrapArchArtifact(arch, defaultVer string, art *BootstrapArchArtifact) (*BootstrapArchArtifact, error) {
	if art == nil {
		return nil, nil
	}
	ver := strings.TrimSpace(art.Version)
	if ver == "" {
		ver = defaultVer
	}
	if !bootstrapVersionPattern.MatchString(ver) {
		return nil, fmt.Errorf("%w: %s 版本号格式无效", ErrBootstrapReleaseInvalid, arch)
	}
	fn := strings.TrimSpace(art.Filename)
	if fn == "" {
		fn = fmt.Sprintf("TikuBootstrap-%s.exe", arch)
	}
	if !bootstrapFilePattern.MatchString(fn) || !strings.Contains(fn, "-"+arch+".") {
		return nil, fmt.Errorf("%w: %s 文件名必须为 TikuBootstrap-%s.exe 或 .msi", ErrBootstrapReleaseInvalid, arch, arch)
	}
	sha := strings.ToLower(strings.TrimSpace(art.SHA256))
	if sha != "" && !bootstrapSHA256Pattern.MatchString(sha) {
		return nil, fmt.Errorf("%w: %s SHA-256 须为 64 位小写十六进制", ErrBootstrapReleaseInvalid, arch)
	}
	return &BootstrapArchArtifact{
		Version:  ver,
		Filename: fn,
		SHA256:   sha,
		Size:     art.Size,
		URLPath:  fmt.Sprintf("%s/%s/%s/%s", BootstrapDownloadsPublicRoute, arch, ver, fn),
	}, nil
}

func UpdateBootstrapReleaseCatalogWithDB(db *gorm.DB, input BootstrapReleaseCatalog) (BootstrapReleaseCatalog, error) {
	if db == nil {
		return BootstrapReleaseCatalog{}, errors.New("数据库不可用")
	}
	ver := strings.TrimSpace(input.Version)
	if ver == "" {
		ver = DefaultBootstrapVersion
	}
	if !bootstrapVersionPattern.MatchString(ver) {
		return BootstrapReleaseCatalog{}, fmt.Errorf("%w: 版本号格式无效", ErrBootstrapReleaseInvalid)
	}
	ch := strings.TrimSpace(input.Channel)
	if ch == "" {
		ch = "stable"
	}
	if ch != "stable" && ch != "beta" {
		return BootstrapReleaseCatalog{}, fmt.Errorf("%w: 通道仅支持 stable 或 beta", ErrBootstrapReleaseInvalid)
	}
	x64, err := normalizeBootstrapArchArtifact("x64", ver, input.X64)
	if err != nil {
		return BootstrapReleaseCatalog{}, err
	}
	x86, err := normalizeBootstrapArchArtifact("x86", ver, input.X86)
	if err != nil {
		return BootstrapReleaseCatalog{}, err
	}
	cat := BootstrapReleaseCatalog{
		Version:      ver,
		Channel:      ch,
		MinVersion:   strings.TrimSpace(input.MinVersion),
		PublishedAt:  strings.TrimSpace(input.PublishedAt),
		X64:          x64,
		X86:          x86,
		ManifestJSON: strings.TrimSpace(input.ManifestJSON),
		ManifestSig:  strings.TrimSpace(input.ManifestSig),
		Notes:        strings.TrimSpace(input.Notes),
	}
	if cat.PublishedAt == "" {
		cat.PublishedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if cat.ManifestJSON == "" {
		mRaw, _ := json.MarshalIndent(map[string]any{
			"version":     cat.Version,
			"channel":     cat.Channel,
			"minVersion":  cat.MinVersion,
			"publishedAt": cat.PublishedAt,
			"x64":         cat.X64,
			"x86":         cat.X86,
		}, "", "  ")
		cat.ManifestJSON = string(mRaw)
	}
	raw, err := json.Marshal(cat)
	if err != nil {
		return BootstrapReleaseCatalog{}, err
	}
	row := entity.SystemSetting{
		Key:    ScriptBootstrapReleaseKey,
		Value:  string(raw),
		Remark: "TikuBootstrap 启动器发布目录",
	}
	if err := db.Session(&gorm.Session{NewDB: true}).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "remark", "updated_at"}),
	}).Create(&row).Error; err != nil {
		return BootstrapReleaseCatalog{}, err
	}
	return cat, nil
}

// SaveBootstrapArtifactWithDB persists an uploaded TikuBootstrap x64/x86 binary
// on disk under BootstrapDownloadRoot and updates the catalog with its SHA-256.
func SaveBootstrapArtifactWithDB(db *gorm.DB, arch, version, filename string, data []byte) (BootstrapReleaseCatalog, error) {
	arch = strings.ToLower(strings.TrimSpace(arch))
	if arch != "x64" && arch != "x86" {
		return BootstrapReleaseCatalog{}, fmt.Errorf("%w: arch 仅支持 x64 或 x86", ErrBootstrapArtifactInvalid)
	}
	version = strings.TrimSpace(version)
	if !bootstrapVersionPattern.MatchString(version) {
		return BootstrapReleaseCatalog{}, fmt.Errorf("%w: 版本号格式无效", ErrBootstrapArtifactInvalid)
	}
	base := filepath.Base(strings.TrimSpace(filename))
	if !bootstrapFilePattern.MatchString(base) || !strings.Contains(base, "-"+arch+".") {
		return BootstrapReleaseCatalog{}, fmt.Errorf("%w: 文件名必须为 TikuBootstrap-%s.exe 或 .msi", ErrBootstrapArtifactInvalid, arch)
	}
	if len(data) < 64 || len(data) > MaxBootstrapArtifactBytes {
		return BootstrapReleaseCatalog{}, fmt.Errorf("%w: 文件大小超出限制", ErrBootstrapArtifactInvalid)
	}
	if strings.HasSuffix(strings.ToLower(base), ".exe") && (data[0] != 'M' || data[1] != 'Z') {
		return BootstrapReleaseCatalog{}, fmt.Errorf("%w: EXE 文件缺少有效 PE (MZ) 头", ErrBootstrapArtifactInvalid)
	}
	destDir := filepath.Join(BootstrapDownloadRoot(), arch, version)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return BootstrapReleaseCatalog{}, err
	}
	destPath := filepath.Join(destDir, base)
	tmpPath := destPath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return BootstrapReleaseCatalog{}, err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return BootstrapReleaseCatalog{}, err
	}
	sum := sha256.Sum256(data)
	art := &BootstrapArchArtifact{
		Version:  version,
		Filename: base,
		SHA256:   hex.EncodeToString(sum[:]),
		Size:     int64(len(data)),
		URLPath:  fmt.Sprintf("%s/%s/%s/%s", BootstrapDownloadsPublicRoute, arch, version, base),
	}
	cur, _ := GetBootstrapReleaseCatalogWithDB(db)
	cur.Version = version
	if arch == "x64" {
		cur.X64 = art
	} else {
		cur.X86 = art
	}
	cur.ManifestJSON = ""
	return UpdateBootstrapReleaseCatalogWithDB(db, cur)
}

func ResolveBootstrapArtifactPath(arch, version, filename string) (string, error) {
	arch = strings.ToLower(strings.TrimSpace(arch))
	if arch != "x64" && arch != "x86" {
		return "", ErrBootstrapArtifactMissing
	}
	if !bootstrapVersionPattern.MatchString(version) || !bootstrapFilePattern.MatchString(filename) {
		return "", ErrBootstrapArtifactMissing
	}
	p := filepath.Join(BootstrapDownloadRoot(), arch, version, filename)
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		return "", ErrBootstrapArtifactMissing
	}
	return p, nil
}
