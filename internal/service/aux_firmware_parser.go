package service

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

const (
	Ch552BoardID        = 0x52
	Ch552ProtocolV3     = 0x30
	Ch552LayoutID       = 0x01
	Ch552CommitMark     = 0xA55A
	Ch552Boot0Base      = 0x0000
	Ch552Boot0HdrOff    = 0x0040
	Ch552Boot0BodyOff   = 0x0060
	Ch552Boot0Size      = 0x1A00 // 6,656 B
	Ch552OnlyABase      = 0x1A00
	Ch552OnlyASize      = 0x1600 // 5,632 B
	Ch552OnlyATrlOff    = 0x15E0
	Ch552CfgBase        = 0x3000
	Ch552CfgSize        = 0x0800 // 2,048 B
	Ch552CopierBase     = 0x3400
	Ch552CopierSize     = 0x0400 // 1,024 B
	Ch552CopierTrlOff   = 0x03E0
	Ch552FullFlashSize  = 0x3800 // 14,336 B
	AuxFirmwareMaxBytes = 2 << 20
)

var (
	ErrAuxFirmwareInvalid     = errors.New("CH552 固件格式无效或校验失败")
	ErrAuxFirmwareABIMismatch = errors.New("OnlyA 与 Boot0 的 BIOS ABI 不匹配，请上传完整固件包")
)

type AuxSegmentHeader struct {
	Magic     string
	Version   int
	ABI       int
	SubVer    int
	CodeBytes int
	SegBase   int
	SegSize   int
	BodyCRC16 uint16
	BodyFlet  uint16
}

type ParsedAuxFirmware struct {
	Version        string
	Board          string
	Protocol       int
	LayoutID       int
	Boot0Version   int
	Boot0ABI       int
	Boot1Version   int
	AppVersion     int
	CopierVersion  int
	Boot0Data      []byte
	OnlyAData      []byte
	CopierData     []byte
	FullData       []byte
	Boot0SHA256    string
	OnlyASHA256    string
	CopierSHA256   string
	FullSHA256     string
	Boot0DigestHex string
	OnlyADigestHex string
	ManifestJSON   string
}

func ch552SegmentDigestHex(seg []byte, hdrOff int) string {
	if len(seg) < hdrOff+24 {
		return ""
	}
	return strings.ToUpper(hex.EncodeToString(seg[hdrOff+16 : hdrOff+24]))
}

func ch552CRC16(data []byte) uint16 {
	var c uint16 = 0xFFFF
	for _, b := range data {
		c ^= uint16(b) << 8
		for i := 0; i < 8; i++ {
			if c&0x8000 != 0 {
				c = (c << 1) ^ 0x1021
			} else {
				c <<= 1
			}
		}
	}
	return c
}

func ch552Fletcher16(data []byte) uint16 {
	var s1, s2 uint8 = 0xFF, 0xFF
	for _, b := range data {
		s1 += b
		s2 += s1
	}
	return uint16(s1) | (uint16(s2) << 8)
}

func sha256HexLower(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func verifyCh552Segment(seg []byte, magic string, hdrOff, bodyOff, bodyLen int) (AuxSegmentHeader, error) {
	if len(seg) < hdrOff+32 || len(seg) < bodyOff+bodyLen {
		return AuxSegmentHeader{}, fmt.Errorf("%w: %s 长度不足 (%d B)", ErrAuxFirmwareInvalid, magic, len(seg))
	}
	p := seg[hdrOff : hdrOff+32]
	if string(p[0:4]) != magic {
		return AuxSegmentHeader{}, fmt.Errorf("%w: 未找到 %s 头部标识", ErrAuxFirmwareInvalid, magic)
	}
	if p[4] != Ch552BoardID || p[5] != Ch552ProtocolV3 || p[6] != Ch552LayoutID {
		return AuxSegmentHeader{}, fmt.Errorf("%w: %s 板型/协议/分区不兼容", ErrAuxFirmwareInvalid, magic)
	}
	if binary.LittleEndian.Uint16(p[30:32]) != Ch552CommitMark {
		return AuxSegmentHeader{}, fmt.Errorf("%w: %s 提交标记无效", ErrAuxFirmwareInvalid, magic)
	}
	if ch552CRC16(p[0:20]) != binary.LittleEndian.Uint16(p[20:22]) ||
		ch552Fletcher16(p[0:20]) != binary.LittleEndian.Uint16(p[22:24]) {
		return AuxSegmentHeader{}, fmt.Errorf("%w: %s 头部双校验失败", ErrAuxFirmwareInvalid, magic)
	}
	body := seg[bodyOff : bodyOff+bodyLen]
	bodyC := ch552CRC16(body)
	bodyF := ch552Fletcher16(body)
	if bodyC != binary.LittleEndian.Uint16(p[16:18]) || bodyF != binary.LittleEndian.Uint16(p[18:20]) {
		return AuxSegmentHeader{}, fmt.Errorf("%w: %s 代码区双校验失败", ErrAuxFirmwareInvalid, magic)
	}
	if magic == "CXB0" {
		if binary.LittleEndian.Uint16(seg[0:2]) != 0x0102 || binary.LittleEndian.Uint16(seg[2:4]) != 0x0000 {
			return AuxSegmentHeader{}, fmt.Errorf("%w: Boot0 复位向量不是 LJMP 0x0100", ErrAuxFirmwareInvalid)
		}
	}
	return AuxSegmentHeader{
		Magic:     magic,
		Version:   int(p[7]),
		ABI:       int(p[8]),
		SubVer:    int(p[9]),
		CodeBytes: int(binary.LittleEndian.Uint16(p[10:12])),
		SegBase:   int(binary.LittleEndian.Uint16(p[12:14])),
		SegSize:   int(binary.LittleEndian.Uint16(p[14:16])),
		BodyCRC16: bodyC,
		BodyFlet:  bodyF,
	}, nil
}

func makeDefaultCh552ConfigV2() []byte {
	cfg := make([]byte, Ch552CfgSize)
	for i := range cfg {
		cfg[i] = 0xFF
	}
	copy(cfg[0:4], "TKHW")
	cfg[4] = 2 // CFG_VERSION
	cfg[5] = 0 // CFG_ACTION_URL
	cfg[6] = 0 // CFG_FMT_URL
	cfg[7] = 0
	binary.LittleEndian.PutUint16(cfg[8:10], 0)
	binary.LittleEndian.PutUint16(cfg[10:12], 0)
	binary.LittleEndian.PutUint16(cfg[12:14], ch552CRC16(cfg[0:12]))
	binary.LittleEndian.PutUint16(cfg[14:16], Ch552CommitMark)
	return cfg
}

func parseIntelHexForCh552(raw []byte) ([]byte, error) {
	text := string(raw)
	out := make([]byte, Ch552FullFlashSize)
	for i := range out {
		out[i] = 0xFF
	}
	eof := false
	anyData := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if eof || !strings.HasPrefix(line, ":") {
			return nil, fmt.Errorf("%w: Intel HEX 帧格式错误", ErrAuxFirmwareInvalid)
		}
		blob, err := hex.DecodeString(line[1:])
		if err != nil || len(blob) < 5 || int(blob[0])+5 != len(blob) {
			return nil, fmt.Errorf("%w: Intel HEX 记录损坏", ErrAuxFirmwareInvalid)
		}
		var sum byte
		for _, b := range blob {
			sum += b
		}
		if sum != 0 {
			return nil, fmt.Errorf("%w: Intel HEX 校验和失败", ErrAuxFirmwareInvalid)
		}
		n := int(blob[0])
		addr := (int(blob[1]) << 8) | int(blob[2])
		recType := blob[3]
		if recType == 1 {
			eof = true
			continue
		}
		if recType != 0 {
			return nil, fmt.Errorf("%w: 仅支持 16 位扁平地址 Intel HEX", ErrAuxFirmwareInvalid)
		}
		if addr+n > Ch552FullFlashSize {
			return nil, fmt.Errorf("%w: Intel HEX 地址超出 14 KiB", ErrAuxFirmwareInvalid)
		}
		copy(out[addr:addr+n], blob[4:4+n])
		anyData = true
	}
	if !eof || !anyData {
		return nil, fmt.Errorf("%w: Intel HEX 缺少数据或结束记录", ErrAuxFirmwareInvalid)
	}
	return out, nil
}

// ParseAuxFirmwareUpload parses an administrator-uploaded CH552 firmware
// artifact (.zip / .bin / .hex / .json) from firmware/Ch552WebHid, verifies
// every self-describing segment header and dual digest, fills any omitted
// companion segment from fallback (when ABI matches), and returns the
// normalized ParsedAuxFirmware ready for storage and manifest serving.
func ParseAuxFirmwareUpload(filename string, raw []byte, versionOverride string, fallback *ParsedAuxFirmware) (ParsedAuxFirmware, error) {
	if len(raw) == 0 || len(raw) > AuxFirmwareMaxBytes {
		return ParsedAuxFirmware{}, fmt.Errorf("%w: 文件大小超出限制", ErrAuxFirmwareInvalid)
	}
	ext := strings.ToLower(path.Ext(strings.TrimSpace(filename)))
	var boot0, onlyA, copier, full []byte
	var manifestVer string

	switch ext {
	case ".zip":
		zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return ParsedAuxFirmware{}, fmt.Errorf("%w: ZIP 解压失败", ErrAuxFirmwareInvalid)
		}
		if len(zr.File) > 32 {
			return ParsedAuxFirmware{}, fmt.Errorf("%w: ZIP 文件条目过多", ErrAuxFirmwareInvalid)
		}
		var totalUncompressed int64
		for _, f := range zr.File {
			if f.FileInfo().IsDir() {
				continue
			}
			base := strings.ToLower(path.Base(f.Name))
			switch base {
			case "boot0.bin", "onlya.bin", "boot0copier.bin", "ch552webhid.bin", "manifest.json":
			default:
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return ParsedAuxFirmware{}, fmt.Errorf("%w: 读取 ZIP 条目失败", ErrAuxFirmwareInvalid)
			}
			data, err := io.ReadAll(io.LimitReader(rc, 256*1024+1))
			_ = rc.Close()
			if err != nil || len(data) > 256*1024 {
				return ParsedAuxFirmware{}, fmt.Errorf("%w: ZIP 条目过大", ErrAuxFirmwareInvalid)
			}
			totalUncompressed += int64(len(data))
			if totalUncompressed > 1<<20 {
				return ParsedAuxFirmware{}, fmt.Errorf("%w: ZIP 解压体积超限", ErrAuxFirmwareInvalid)
			}
			switch base {
			case "boot0.bin":
				boot0 = data
			case "onlya.bin":
				onlyA = data
			case "boot0copier.bin":
				copier = data
			case "ch552webhid.bin":
				full = data
			case "manifest.json":
				var m struct {
					Version string `json:"version"`
				}
				if json.Unmarshal(data, &m) == nil {
					manifestVer = strings.TrimSpace(m.Version)
				}
			}
		}
	case ".json":
		var payload struct {
			Manifest struct {
				Version string `json:"version"`
			} `json:"manifest"`
			Boot0     string `json:"boot0"`
			OnlyA     string `json:"onlyA"`
			Copier    string `json:"copier"`
			FullImage string `json:"fullImage"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return ParsedAuxFirmware{}, fmt.Errorf("%w: JSON 解析失败", ErrAuxFirmwareInvalid)
		}
		manifestVer = strings.TrimSpace(payload.Manifest.Version)
		decode := func(s string) ([]byte, error) {
			if strings.TrimSpace(s) == "" {
				return nil, nil
			}
			return base64.StdEncoding.DecodeString(strings.TrimSpace(s))
		}
		var err error
		if boot0, err = decode(payload.Boot0); err != nil {
			return ParsedAuxFirmware{}, fmt.Errorf("%w: boot0 base64 无效", ErrAuxFirmwareInvalid)
		}
		if onlyA, err = decode(payload.OnlyA); err != nil {
			return ParsedAuxFirmware{}, fmt.Errorf("%w: onlyA base64 无效", ErrAuxFirmwareInvalid)
		}
		if copier, err = decode(payload.Copier); err != nil {
			return ParsedAuxFirmware{}, fmt.Errorf("%w: copier base64 无效", ErrAuxFirmwareInvalid)
		}
		if full, err = decode(payload.FullImage); err != nil {
			return ParsedAuxFirmware{}, fmt.Errorf("%w: fullImage base64 无效", ErrAuxFirmwareInvalid)
		}
	case ".hex":
		img, err := parseIntelHexForCh552(raw)
		if err != nil {
			return ParsedAuxFirmware{}, err
		}
		full = img
	case ".bin":
		switch len(raw) {
		case Ch552FullFlashSize:
			full = append([]byte(nil), raw...)
		case Ch552Boot0Size:
			boot0 = append([]byte(nil), raw...)
		case Ch552OnlyASize:
			onlyA = append([]byte(nil), raw...)
		case Ch552CopierSize:
			copier = append([]byte(nil), raw...)
		default:
			return ParsedAuxFirmware{}, fmt.Errorf("%w: 不支持的 BIN 长度 %d B（需为 14336/6656/5632/1024 B）", ErrAuxFirmwareInvalid, len(raw))
		}
	default:
		return ParsedAuxFirmware{}, fmt.Errorf("%w: 仅支持 .zip / .bin / .hex / .json 格式", ErrAuxFirmwareInvalid)
	}

	if len(full) == Ch552FullFlashSize {
		if len(boot0) == 0 {
			boot0 = append([]byte(nil), full[:Ch552Boot0Size]...)
		}
		if len(onlyA) == 0 {
			onlyA = append([]byte(nil), full[Ch552OnlyABase:Ch552OnlyABase+Ch552OnlyASize]...)
		}
	}

	// Fill any omitted companion segments from fallback (current or embedded default).
	if len(boot0) == 0 && fallback != nil && len(fallback.Boot0Data) == Ch552Boot0Size {
		boot0 = append([]byte(nil), fallback.Boot0Data...)
	}
	if len(onlyA) == 0 && fallback != nil && len(fallback.OnlyAData) == Ch552OnlyASize {
		onlyA = append([]byte(nil), fallback.OnlyAData...)
	}
	if len(copier) == 0 && fallback != nil && len(fallback.CopierData) == Ch552CopierSize {
		copier = append([]byte(nil), fallback.CopierData...)
	}

	if len(boot0) != Ch552Boot0Size || len(onlyA) != Ch552OnlyASize || len(copier) != Ch552CopierSize {
		return ParsedAuxFirmware{}, fmt.Errorf("%w: 缺少完整的 Boot0/OnlyA/Boot0Copier 分段，请上传完整固件包", ErrAuxFirmwareInvalid)
	}

	b0Hdr, err := verifyCh552Segment(boot0, "CXB0", Ch552Boot0HdrOff, Ch552Boot0BodyOff, Ch552Boot0Size-Ch552Boot0BodyOff)
	if err != nil {
		return ParsedAuxFirmware{}, err
	}
	oaHdr, err := verifyCh552Segment(onlyA, "CXA1", Ch552OnlyATrlOff, 0, Ch552OnlyATrlOff)
	if err != nil {
		return ParsedAuxFirmware{}, err
	}
	cpHdr, err := verifyCh552Segment(copier, "CXCP", Ch552CopierTrlOff, 0, Ch552CopierTrlOff)
	if err != nil {
		return ParsedAuxFirmware{}, err
	}
	if b0Hdr.ABI != oaHdr.ABI || b0Hdr.ABI != cpHdr.ABI {
		return ParsedAuxFirmware{}, ErrAuxFirmwareABIMismatch
	}

	// Canonical 14,336 B full flash image: Boot0 + OnlyA + default Config v2 (or preserved from full if valid).
	canonicalFull := make([]byte, Ch552FullFlashSize)
	copy(canonicalFull[0:Ch552Boot0Size], boot0)
	copy(canonicalFull[Ch552OnlyABase:Ch552OnlyABase+Ch552OnlyASize], onlyA)
	copy(canonicalFull[Ch552CfgBase:], makeDefaultCh552ConfigV2())

	ver := strings.TrimSpace(versionOverride)
	if ver == "" {
		ver = manifestVer
	}
	if ver == "" {
		ver = fmt.Sprintf("3.%d.%d", b0Hdr.Version, oaHdr.Version)
	}
	if len(ver) > 64 {
		ver = ver[:64]
	}

	parsed := ParsedAuxFirmware{
		Version:        ver,
		Board:          "CH552",
		Protocol:       Ch552ProtocolV3,
		LayoutID:       Ch552LayoutID,
		Boot0Version:   b0Hdr.Version,
		Boot0ABI:       b0Hdr.ABI,
		Boot1Version:   oaHdr.SubVer,
		AppVersion:     oaHdr.Version,
		CopierVersion:  cpHdr.Version,
		Boot0Data:      boot0,
		OnlyAData:      onlyA,
		CopierData:     copier,
		FullData:       canonicalFull,
		Boot0SHA256:    sha256HexLower(boot0),
		OnlyASHA256:    sha256HexLower(onlyA),
		CopierSHA256:   sha256HexLower(copier),
		FullSHA256:     sha256HexLower(canonicalFull),
		Boot0DigestHex: ch552SegmentDigestHex(boot0, Ch552Boot0HdrOff),
		OnlyADigestHex: ch552SegmentDigestHex(onlyA, Ch552OnlyATrlOff),
	}
	parsed.ManifestJSON = buildAuxFirmwareManifestJSON(parsed)
	return parsed, nil
}

func buildAuxFirmwareManifestJSON(p ParsedAuxFirmware) string {
	manifest := map[string]any{
		"schemaVersion":  3,
		"board":          p.Board,
		"protocol":       p.Protocol,
		"layoutId":       p.LayoutID,
		"layout":         "CH552-Boot0-OnlyA-v3",
		"version":        p.Version,
		"boot0Version":   p.Boot0Version,
		"boot0Abi":       p.Boot0ABI,
		"boot1Version":   p.Boot1Version,
		"appVersion":     p.AppVersion,
		"copierVersion":  p.CopierVersion,
		"boot0DigestHex": p.Boot0DigestHex,
		"onlyADigestHex": p.OnlyADigestHex,
		"configVersion":  2,
		"vid":            0x1209,
		"pid":            0xC55D,
		"bcdDevice":      0x0300,
		"usagePage":      0xFF52,
		"usage":          2,
		"defaultName":    "ChaoXing-Plus-Tools",
		"defaultUrl":     "https://tiku.zelly.cn",
		"windowMs":       2500,
		"trialTimeoutMs": 45000,
		"flashSize":      Ch552FullFlashSize,
		"partitions": map[string]any{
			"boot0": map[string]any{
				"base":       Ch552Boot0Base,
				"size":       Ch552Boot0Size,
				"headerAddr": Ch552Boot0HdrOff,
				"file":       "Boot0.bin",
				"sha256":     p.Boot0SHA256,
				"crc16":      ch552CRC16(p.Boot0Data),
				"fletcher16": ch552Fletcher16(p.Boot0Data),
				"digestHex":  p.Boot0DigestHex,
			},
			"onlyA": map[string]any{
				"base":        Ch552OnlyABase,
				"size":        Ch552OnlyASize,
				"trailerAddr": Ch552OnlyABase + Ch552OnlyATrlOff,
				"file":        "OnlyA.bin",
				"sha256":      p.OnlyASHA256,
				"crc16":       ch552CRC16(p.OnlyAData),
				"fletcher16":  ch552Fletcher16(p.OnlyAData),
				"digestHex":   p.OnlyADigestHex,
			},
			"config": map[string]any{
				"base":            Ch552CfgBase,
				"size":            Ch552CfgSize,
				"headerSize":      16,
				"maxCommandBytes": Ch552CfgSize - 16,
			},
			"copier": map[string]any{
				"base":        Ch552CopierBase,
				"size":        Ch552CopierSize,
				"trailerAddr": Ch552CopierBase + Ch552CopierTrlOff,
				"file":        "Boot0Copier.bin",
				"sha256":      p.CopierSHA256,
				"crc16":       ch552CRC16(p.CopierData),
				"fletcher16":  ch552Fletcher16(p.CopierData),
			},
		},
		"fullImage": map[string]any{
			"file":    "Ch552WebHid.bin",
			"hexFile": "Ch552WebHid.hex",
			"size":    len(p.FullData),
			"sha256":  p.FullSHA256,
		},
	}
	raw, _ := json.Marshal(manifest)
	return string(raw)
}
