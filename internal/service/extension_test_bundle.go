package service

import (
	"archive/zip"
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const ordinaryNativeMarker = "普通 Windows 原生通道 v1"

// The production release flag is a capability hint. It is derived from the
// signed manifest, not a field supplied by the update server or metadata file.
func supportsOrdinaryNative(data []byte) bool {
	var m struct {
		VersionName string   `json:"version_name"`
		Permissions []string `json:"permissions"`
		Background  struct {
			Worker string `json:"service_worker"`
			Type   string `json:"type"`
		} `json:"background"`
	}
	if json.Unmarshal(data, &m) != nil || !slices.Contains(m.Permissions, "nativeMessaging") {
		return false
	}
	if m.VersionName == ordinaryNativeMarker {
		return true
	}
	// The shared build receives its display marker only in the host's
	// temporary profile after the package has been verified.
	slices.Sort(m.Permissions)
	return m.VersionName == "" && slices.Equal(m.Permissions, []string{"alarms", "nativeMessaging", "storage"}) &&
		m.Background.Worker == "extension-worker.js" && m.Background.Type == "module"
}

func crxBytesField(tag uint64, data []byte) []byte {
	buf := binary.AppendUvarint(nil, tag<<3|2)
	buf = binary.AppendUvarint(buf, uint64(len(data)))
	return append(buf, data...)
}

// A different ephemeral developer key belongs to each ZIP. The private key is
// never exported and no publisher identity is copied from a production CRX.
func signTestExtension(archive []byte) ([]byte, error) {
	if !bytes.HasPrefix(archive, []byte("PK\x03\x04")) {
		return nil, ErrInvalidTestExtension
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, ErrTestExtensionStorage
	}
	spki, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, ErrTestExtensionStorage
	}
	keyHash := sha256.Sum256(spki)
	signed := crxBytesField(1, keyHash[:16])
	digest := sha256.New()
	digest.Write([]byte("CRX3 SignedData\x00"))
	digest.Write(binary.LittleEndian.AppendUint32(nil, uint32(len(signed))))
	digest.Write(signed)
	digest.Write(archive)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest.Sum(nil))
	if err != nil {
		return nil, ErrTestExtensionStorage
	}
	proof := append(crxBytesField(1, spki), crxBytesField(2, sig)...)
	header := append(crxBytesField(2, proof), crxBytesField(10000, signed)...)
	if 12+len(header)+len(archive) > MaxExtensionTestBytes {
		return nil, ErrTestExtensionTooLarge
	}
	pkg := make([]byte, 0, 12+len(header)+len(archive))
	pkg = append(pkg, "Cr24"...)
	pkg = binary.LittleEndian.AppendUint32(pkg, 3)
	pkg = binary.LittleEndian.AppendUint32(pkg, uint32(len(header)))
	pkg = append(pkg, header...)
	return append(pkg, archive...), nil
}

func inspectTestExtension(data []byte, format string, updated time.Time) (ExtensionTestRelease, error) {
	var result ExtensionTestRelease
	if format != "zip" && format != "crx" {
		return result, ErrInvalidTestExtension
	}
	verified, err := verifyCRX3(data, "")
	// The Windows verifier requires a matching RSA proof. An ECDSA-only
	// signature, even a valid one, cannot establish that native binding.
	if err != nil || len(verified.rsaKey) == 0 || format == "zip" && verified.id == DefaultEdgeExtensionID {
		return result, ErrInvalidTestExtension
	}
	name, version, ok := validateTestArchive(verified.archive, verified.rsaKey)
	if !ok {
		return result, ErrInvalidTestExtension
	}
	digest := extensionSHA256(data)
	result.ExtensionRelease = ExtensionRelease{
		Source: "test", ExtensionID: verified.id, Version: version, Name: name, Size: int64(len(data)), SHA256: digest,
		DownloadURL: "/api/extension-test/download?sha256=" + digest, UpdatedAt: updated, CheckedAt: updated, OrdinaryNative: true,
	}
	result.Format = format
	result.OriginalSHA256 = digest
	if format == "zip" {
		result.OriginalSHA256 = extensionSHA256(verified.archive)
	}
	return result, nil
}

func safeTestExtensionPath(name string) bool {
	if name == "." || !fs.ValidPath(name) || len(name) >= 1024 || strings.ContainsAny(name, "\\:\"<>|*?") ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for _, component := range strings.Split(name, "/") {
		if len(component) > 255 || strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
			return false
		}
		base, _, _ := strings.Cut(strings.ToUpper(component), ".")
		switch strings.TrimRight(base, " ") {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9' {
			return false
		}
	}
	return true
}

// Match Win32's supported ZIP subset. Verify the central and local names,
// method and flags agree; zip.Reader alone uses the central directory name.
func testZipLayout(data []byte, entries []*zip.File) bool {
	if len(data) < 22 || len(entries) == 0 || len(entries) > 512 || !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		return false
	}
	end := data[len(data)-22:]
	u16, u32 := binary.LittleEndian.Uint16, binary.LittleEndian.Uint32
	pos := int64(u32(end[16:]))
	if u32(end) != 0x06054b50 || u32(end[4:]) != 0 || u16(end[20:]) != 0 || u16(end[8:]) != u16(end[10:]) ||
		int(u16(end[10:])) != len(entries) || pos+int64(u32(end[12:])) != int64(len(data)-22) {
		return false
	}
	start := pos
	for _, entry := range entries {
		if pos+46 > int64(len(data)) {
			return false
		}
		d := data[pos:]
		if u32(d) != 0x02014b50 || u16(d[34:]) != 0 || int(u16(d[28:])) != len(entry.Name) {
			return false
		}
		pos += 46 + int64(len(entry.Name)) + int64(u16(d[30:])) + int64(u16(d[32:]))
		off := int64(u32(d[42:]))
		if off+30+int64(len(entry.Name)) > start {
			return false
		}
		local := data[off:]
		if u32(local) != 0x04034b50 || u16(local[6:]) != entry.Flags || u16(local[8:]) != entry.Method ||
			int(u16(local[26:])) != len(entry.Name) || string(local[30:30+len(entry.Name)]) != entry.Name {
			return false
		}
		content := off + 30 + int64(len(entry.Name)) + int64(u16(local[28:]))
		if content > start || entry.CompressedSize64 > uint64(start-content) {
			return false
		}
	}
	return pos == int64(len(data)-22)
}

func validateTestArchive(archive, public []byte) (string, string, bool) {
	// Limit all central-directory allocations before archive/zip expands them.
	if len(archive) < 22 {
		return "", "", false
	}
	end := archive[len(archive)-22:]
	if binary.LittleEndian.Uint32(end) != 0x06054b50 || binary.LittleEndian.Uint16(end[10:]) > 512 ||
		binary.LittleEndian.Uint32(end[12:]) > 1<<20 || binary.LittleEndian.Uint16(end[20:]) != 0 {
		return "", "", false
	}
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil || !testZipLayout(archive, z.File) {
		return "", "", false
	}
	files := make(map[string]bool)
	names := make(map[string]bool)
	var manifest, config []byte
	var total uint64
	for _, f := range z.File {
		name := strings.TrimSuffix(f.Name, "/")
		folded := strings.ToLower(name)
		_, duplicate := names[folded]
		isDir := name != f.Name
		if duplicate || !safeTestExtensionPath(name) || f.Flags&^0x080e != 0 ||
			(f.Method != zip.Store && f.Method != zip.Deflate) || f.Mode()&fs.ModeSymlink != 0 ||
			(isDir && f.UncompressedSize64 != 0) || (!isDir && !f.Mode().IsRegular()) ||
			f.UncompressedSize64 > 16<<20 || (name == "manifest.json" && f.UncompressedSize64 > 256<<10) ||
			(f.UncompressedSize64 > 1<<20 && f.CompressedSize64 < f.UncompressedSize64/500) {
			return "", "", false
		}
		total += f.UncompressedSize64
		if total > 64<<20 {
			return "", "", false
		}
		names[folded] = isDir
		if isDir {
			continue
		}
		reader, err := f.Open()
		if err != nil {
			return "", "", false
		}
		// Reading through EOF checks size and CRC also for non-manifest assets.
		var target io.Writer = io.Discard
		var data bytes.Buffer
		if name == "manifest.json" || name == "extension-worker.js" || name == "extension-agreement-worker.js" ||
			name == "ordinary-native-authority.js" || name == "extension-agreement-config.js" {
			target = &data
		}
		n, err := io.Copy(target, io.LimitReader(reader, int64(f.UncompressedSize64)+1))
		if closeErr := reader.Close(); err != nil || closeErr != nil || uint64(n) != f.UncompressedSize64 {
			return "", "", false
		}
		switch name {
		case "manifest.json":
			manifest = data.Bytes()
		case "extension-worker.js":
			if !bytes.Contains(data.Bytes(), []byte("./extension-agreement-worker.js")) ||
				!bytes.Contains(data.Bytes(), []byte("./extension-agreement-config.js")) {
				return "", "", false
			}
		case "extension-agreement-worker.js":
			if !bytes.Contains(data.Bytes(), []byte("./ordinary-native-authority.js")) {
				return "", "", false
			}
		case "ordinary-native-authority.js":
			if !bytes.Contains(data.Bytes(), []byte("sendNativeMessage")) {
				return "", "", false
			}
		case "extension-agreement-config.js":
			config = data.Bytes()
		}
		if n > 0 {
			files[name] = true
		}
	}
	for name := range names {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if directory, exists := names[parent]; exists && !directory {
				return "", "", false
			}
		}
	}
	for _, name := range []string{"extension-worker.js", "extension-agreement-config.js", "extension-agreement-worker.js",
		"ordinary-native-authority.js", "extension-entry.js", "chaoxing-plus.js"} {
		if !files[name] {
			return "", "", false
		}
	}
	return validateTestManifest(manifest, config, public, files)
}

// Reject duplicate keys in nested objects too. The Windows loader will
// reject these instead of silently applying the last occurrence.
func testManifestObjects(raw []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	tokens := 0
	var visit func(int) bool
	visit = func(depth int) bool {
		tokens++
		if depth > 32 || tokens > 8192 {
			return false
		}
		next, err := decoder.Token()
		if err != nil {
			return false
		}
		kind, ok := next.(json.Delim)
		if !ok {
			return true
		}
		if kind != '{' && kind != '[' {
			return false
		}
		seen := make(map[string]bool)
		for decoder.More() {
			if kind == '{' {
				key, err := decoder.Token()
				name, ok := key.(string)
				name = strings.ToLower(name)
				tokens++
				if err != nil || !ok || seen[name] || len(name) > 255 {
					return false
				}
				seen[name] = true
			}
			if !visit(depth + 1) {
				return false
			}
		}
		_, err = decoder.Token()
		return err == nil
	}
	return visit(0)
}

func validateTestManifest(data, config, public []byte, files map[string]bool) (string, string, bool) {
	var m struct {
		Name            string   `json:"name"`
		Version         string   `json:"version"`
		ManifestVersion int      `json:"manifest_version"`
		Permissions     []string `json:"permissions"`
		Hosts           []string `json:"host_permissions"`
		Background      struct {
			Worker string `json:"service_worker"`
			Type   string `json:"type"`
		} `json:"background"`
		ContentScripts []struct {
			JS      []string `json:"js"`
			Matches []string `json:"matches"`
		} `json:"content_scripts"`
	}
	fields, ok := presetObject(data, 1, 64)
	if !ok || !utf8.Valid(data) || !testManifestObjects(data) || !supportsOrdinaryNative(data) || json.Unmarshal(data, &m) != nil ||
		m.ManifestVersion != 3 || strings.TrimSpace(m.Name) == "" || len(m.Name) >= 1024 ||
		strings.IndexFunc(m.Name, unicode.IsControl) >= 0 || compareExtensionVersions(m.Version, m.Version) != 0 ||
		m.Background.Worker != "extension-worker.js" || m.Background.Type != "module" ||
		!slices.Equal(m.Hosts, []string{"*://*.chaoxing.com/*"}) {
		return "", "", false
	}
	for _, field := range []string{"name", "version", "permissions", "manifest_version", "background", "host_permissions", "content_scripts"} {
		if fields[field] == nil {
			return "", "", false
		}
	}
	if raw, ok := fields["key"]; ok {
		var key string
		if json.Unmarshal(raw, &key) != nil || key != base64.StdEncoding.EncodeToString(public) {
			return "", "", false
		}
	}
	for _, disallowed := range []string{"optional_permissions", "optional_host_permissions", "externally_connectable", "devtools_page"} {
		if _, ok := fields[disallowed]; ok {
			return "", "", false
		}
	}
	if !bytes.Contains(config, []byte("export const defaultBase")) || !bytes.Contains(config, []byte("export const ordinaryNative")) {
		return "", "", false
	}
	if _, legacy := fields["version_name"]; legacy {
		if !bytes.Contains(config, []byte("export const ordinaryNative = true;")) {
			return "", "", false
		}
	} else if !files["ordinary-provider.js"] || !files["ordinary-question-cache.js"] ||
		!bytes.Contains(config, []byte("getManifest")) || !bytes.Contains(config, []byte("version_name")) {
		return "", "", false
	}
	permissions := slices.Clone(m.Permissions)
	slices.Sort(permissions)
	if !slices.Equal(permissions, []string{"nativeMessaging", "storage"}) &&
		!slices.Equal(permissions, []string{"alarms", "nativeMessaging", "storage"}) {
		return "", "", false
	}
	var entry, bundle bool
	for _, script := range m.ContentScripts {
		if len(script.Matches) == 0 {
			return "", "", false
		}
		for _, pattern := range script.Matches {
			if !strings.HasPrefix(pattern, "*://*.chaoxing.com/") {
				return "", "", false
			}
		}
		for _, name := range script.JS {
			if !files[name] {
				return "", "", false
			}
			entry = entry || name == "extension-entry.js"
			bundle = bundle || name == "chaoxing-plus.js"
		}
	}
	return m.Name, m.Version, entry && bundle
}
