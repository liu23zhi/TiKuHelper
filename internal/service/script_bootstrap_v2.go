package service

import (
	"fmt"
	"net/url"
	"strings"
)

const (
	ScriptProtocolHeader = "X-Tiku-Script-Protocol"
	ScriptProtocolV2     = "2"

	ScriptCommandFormatBootstrapHTTP  = "bootstrapHttp"
	ScriptCommandFormatBootstrapHTTPS = "bootstrapHttps"
	ScriptCommandFormatBootstrapCurl  = "bootstrapCurl"
)

// ScriptCommandSet enumerates every supported v2 Stage 0 launcher command for a
// given script entry URL. DefaultFormat always points to the highest-compatibility
// format (bootstrapHttp: works from Windows 7 RTM SP0/SP1 through Windows 11).
type ScriptCommandSet struct {
	DefaultFormat  string `json:"defaultFormat"`
	BootstrapHTTP  string `json:"bootstrapHttp"`
	BootstrapHTTPS string `json:"bootstrapHttps"`
	BootstrapCurl  string `json:"bootstrapCurl"`
}

func bootstrapArchDownloadURL(entryOrigin string, useHTTP bool, art *BootstrapArchArtifact, arch string) (string, string) {
	parsed, err := url.Parse(strings.TrimSpace(entryOrigin))
	if err != nil || parsed.Host == "" {
		return "", ""
	}
	scheme := parsed.Scheme
	if useHTTP && strings.EqualFold(scheme, "https") && parsed.Port() == "" {
		scheme = "http"
	} else if !useHTTP && strings.EqualFold(scheme, "http") && !IsPrivateScriptHost(parsed.Host) {
		scheme = "https"
	}
	urlPath := fmt.Sprintf("%s/%s/%s/TikuBootstrap-%s.exe", BootstrapDownloadsPublicRoute, arch, DefaultBootstrapVersion, arch)
	sha := ""
	if art != nil {
		if strings.TrimSpace(art.URLPath) != "" {
			urlPath = strings.TrimSpace(art.URLPath)
		}
		sha = strings.ToLower(strings.TrimSpace(art.SHA256))
	}
	return scheme + "://" + parsed.Host + urlPath, sha
}

// ps2Stage0MinimizeSnippet minimizes the visible PowerShell window at download
// start using Win32 ShowWindow(GetConsoleWindow(), SW_MINIMIZE=6).
// Uses [char]34 instead of inner double quotes so -Command "..." parses cleanly
// through Win+R, cmd.exe, and PowerShell 2.0–7 without quote-splitting.
// NEVER uses -WindowStyle Hidden or SW_HIDE (compliant with v1.1 window policy).
const ps2Stage0MinimizeSnippet = `$q=[char]34;$w=Add-Type -Name W -Namespace T -PassThru -MemberDefinition ('[DllImport('+$q+'kernel32.dll'+$q+')]public static extern IntPtr GetConsoleWindow();[DllImport('+$q+'user32.dll'+$q+')]public static extern bool ShowWindow(IntPtr h,int n);');$h=$w::GetConsoleWindow();if($h -ne [IntPtr]::Zero){[void]$w::ShowWindow($h,6)};`

// ps2Stage0AuxSnCaptureSnippet captures the first connected CH552 chip SN
// (USB\VID_1209&PID_C55D\<8HEX>) as the VERY FIRST step of script startup before
// downloading or executing anything, so unplugging immediately afterward still
// preserves the SN in $env:TIKU_AUX_DEVICE_SN. Zero inner double quotes.
const ps2Stage0AuxSnCaptureSnippet = `try{$d=Get-WmiObject Win32_PnPEntity -EA 0|?{$_.PNPDeviceID -like 'USB\VID_1209&PID_C55D\*'}|Select -First 1;if($d -and $d.PNPDeviceID -match '([0-9A-Fa-f]{8})$'){$env:TIKU_AUX_DEVICE_SN=$Matches[1].ToUpper()}}catch{};`

func buildPS2BootstrapCommand(entryURL string, useHTTP bool, cat BootstrapReleaseCatalog) string {
	parsed, err := url.Parse(strings.TrimSpace(entryURL))
	if err != nil || parsed.Host == "" || strings.ContainsAny(entryURL, " '\"`;$`\\\t\r\n?#") {
		return ""
	}
	origin := parsed.Scheme + "://" + parsed.Host
	url64, sha64 := bootstrapArchDownloadURL(origin, useHTTP, cat.X64, "x64")
	url86, sha86 := bootstrapArchDownloadURL(origin, useHTTP, cat.X86, "x86")
	if url64 == "" || url86 == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(`powershell -NoProfile -ExecutionPolicy Bypass -Command "`)
	// Step 1: capture CH552 SN immediately before any network I/O.
	b.WriteString(ps2Stage0AuxSnCaptureSnippet)
	// Step 2: minimize visible console window upon starting download (SW_MINIMIZE = 6).
	b.WriteString(ps2Stage0MinimizeSnippet)
	if !useHTTP {
		b.WriteString(`try{[Net.ServicePointManager]::SecurityProtocol=[Net.ServicePointManager]::SecurityProtocol -bor 3072}catch{};`)
	}
	b.WriteString(`$a=if([IntPtr]::Size -eq 8){'x64'}else{'x86'};`)
	b.WriteString(`$u=if($a -eq 'x64'){'` + url64 + `'}else{'` + url86 + `'};`)
	b.WriteString(`$h=if($a -eq 'x64'){'` + sha64 + `'}else{'` + sha86 + `'};`)
	b.WriteString(`$d=if($env:LOCALAPPDATA){Join-Path $env:LOCALAPPDATA 'TikuBootstrap'}else{Join-Path $env:TEMP 'TikuBootstrap'};`)
	b.WriteString(`[void](New-Item -ItemType Directory -Force -Path $d);`)
	b.WriteString(`$e=Join-Path $d 'TikuBootstrap.exe';`)
	b.WriteString(`$t=$e+'.dl';`)
	b.WriteString(`$ok=$false;`)
	b.WriteString(`if((Test-Path $e) -and $h){$s=[Security.Cryptography.SHA256]::Create();$f=[IO.File]::OpenRead($e);try{$ok=([BitConverter]::ToString($s.ComputeHash($f)).Replace('-','').ToLower() -eq $h)}finally{$f.Close();$s.Dispose()}};`)
	b.WriteString(`if(-not $ok){(New-Object Net.WebClient).DownloadFile($u,$t);`)
	b.WriteString(`if($h){$s=[Security.Cryptography.SHA256]::Create();$f=[IO.File]::OpenRead($t);try{$g=[BitConverter]::ToString($s.ComputeHash($f)).Replace('-','').ToLower()}finally{$f.Close();$s.Dispose()};if($g -ne $h){Remove-Item $t -Force -EA 0;throw 'SHA256 mismatch'}};`)
	b.WriteString(`Move-Item -Force $t $e};`)
	b.WriteString(`& $e --entry '` + strings.TrimRight(entryURL, "/") + `'"`)
	return b.String()
}

func buildCurlBootstrapCommand(entryURL string, cat BootstrapReleaseCatalog) string {
	parsed, err := url.Parse(strings.TrimSpace(entryURL))
	if err != nil || parsed.Host == "" || strings.ContainsAny(entryURL, " '\"`;$`\\\t\r\n?#") {
		return ""
	}
	origin := parsed.Scheme + "://" + parsed.Host
	url64, sha64 := bootstrapArchDownloadURL(origin, false, cat.X64, "x64")
	url86, sha86 := bootstrapArchDownloadURL(origin, false, cat.X86, "x86")
	if url64 == "" || url86 == "" {
		return ""
	}
	var b strings.Builder
	b.WriteString(`powershell -NoProfile -ExecutionPolicy Bypass -Command "`)
	b.WriteString(ps2Stage0AuxSnCaptureSnippet)
	b.WriteString(ps2Stage0MinimizeSnippet)
	b.WriteString(`$a=if([IntPtr]::Size -eq 8){'x64'}else{'x86'};`)
	b.WriteString(`$u=if($a -eq 'x64'){'` + url64 + `'}else{'` + url86 + `'};`)
	b.WriteString(`$h=if($a -eq 'x64'){'` + sha64 + `'}else{'` + sha86 + `'};`)
	b.WriteString(`$d=if($env:LOCALAPPDATA){Join-Path $env:LOCALAPPDATA 'TikuBootstrap'}else{Join-Path $env:TEMP 'TikuBootstrap'};`)
	b.WriteString(`[void](New-Item -ItemType Directory -Force -Path $d);`)
	b.WriteString(`$e=Join-Path $d 'TikuBootstrap.exe';$t=$e+'.dl';`)
	b.WriteString(`curl.exe -fsSL --proto =https --tlsv1.2 -o $t $u;if($LASTEXITCODE -ne 0){throw 'curl failed'};`)
	b.WriteString(`if($h){$s=[Security.Cryptography.SHA256]::Create();$f=[IO.File]::OpenRead($t);try{$g=[BitConverter]::ToString($s.ComputeHash($f)).Replace('-','').ToLower()}finally{$f.Close();$s.Dispose()};if($g -ne $h){Remove-Item $t -Force -EA 0;throw 'SHA256 mismatch'}};`)
	b.WriteString(`Move-Item -Force $t $e;& $e --entry '` + strings.TrimRight(entryURL, "/") + `'"`)
	return b.String()
}

// BuildScriptCommandSet builds all 3 Windows v2 Stage 0 launcher commands for
// an entry URL (long or short). DefaultFormat is always bootstrapHttp (Win7 RTM–Win11).
func BuildScriptCommandSet(entryURL string, cat BootstrapReleaseCatalog) ScriptCommandSet {
	httpCmd := buildPS2BootstrapCommand(entryURL, true, cat)
	httpsCmd := buildPS2BootstrapCommand(entryURL, false, cat)
	curlCmd := buildCurlBootstrapCommand(entryURL, cat)
	return ScriptCommandSet{
		DefaultFormat:  ScriptCommandFormatBootstrapHTTP,
		BootstrapHTTP:  httpCmd,
		BootstrapHTTPS: httpsCmd,
		BootstrapCurl:  curlCmd,
	}
}
