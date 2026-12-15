package testfixture

import (
	"archive/zip"
	"bytes"
	"io"
)

// ExtensionFiles models only the build's archive layout. No script is executed.
func ExtensionFiles(legacy bool) map[string]string {
	const manifest = `{"manifest_version":3,"name":"本机构建","version":"6.3.0",
		"host_permissions":["*://*.chaoxing.com/*"],
		"background":{"service_worker":"extension-worker.js","type":"module"},
		"content_scripts":[{"matches":["*://*.chaoxing.com/*"],"js":["extension-entry.js","chaoxing-plus.js"]}],`
	const base = "export const defaultBase = 'https://fixture.invalid';\n"
	files := map[string]string{
		"manifest.json":                 manifest + `"permissions":["storage","alarms","nativeMessaging"]}`,
		"extension-agreement-config.js": base + `export const ordinaryNative = globalThis.chrome?.runtime?.getManifest?.().version_name === '普通 Windows 原生通道 v1';`,
		"extension-worker.js":           "import './extension-agreement-worker.js'; import './extension-agreement-config.js';",
		"extension-agreement-worker.js": "import './ordinary-native-authority.js';",
		"ordinary-native-authority.js":  "// sendNativeMessage",
		"ordinary-provider.js":          "// provider",
		"ordinary-question-cache.js":    "// cache",
		"extension-entry.js":            "// entry",
		"chaoxing-plus.js":              "// bundle",
	}
	if legacy {
		files["manifest.json"] = manifest + `"version_name":"普通 Windows 原生通道 v1","permissions":["storage","nativeMessaging"]}`
		files["extension-agreement-config.js"] = base + "export const ordinaryNative = true;"
		delete(files, "ordinary-provider.js")
		delete(files, "ordinary-question-cache.js")
	}
	return files
}

func ExtensionZIP(files map[string]string) ([]byte, error) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range files {
		out, err := w.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err = io.WriteString(out, body); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
