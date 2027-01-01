<#
.SYNOPSIS
  Build TikuBootstrap-x64.exe and TikuBootstrap-x86.exe statically linked with
  mbed TLS 3.6.3 LTS (Windows 7 RTM - Windows 11, zero external DLL deps).
#>
[CmdletBinding()]
param(
    [string]$Version = "1.0.0",
    [string]$MinVersion = "1.0.0",
    [string]$Channel = "stable",
    [string[]]$Arches = @("x64", "x86"),
    [string]$SpkiPinPrimary = "",
    [string]$SpkiPinBackup = "",
    [string]$ManifestPubKeyHex = "",
    [string]$ManifestPrivKeyPath = "",
    [string]$CodeSignPfx = "",
    [string]$CodeSignPassword = "",
    [string]$TimestampUrl = "http://timestamp.digicert.com",
    [string]$MbedTlsSourceDir = ""
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $MyInvocation.MyCommand.Path
$CacheDir = Join-Path $Root ".cache"
$BuildRoot = Join-Path $Root "build"
$DistDir = Join-Path $Root "dist"
New-Item -ItemType Directory -Force -Path $CacheDir, $BuildRoot, $DistDir | Out-Null

$MbedTlsVersion = "3.6.3"
$MbedTlsUrl = "https://github.com/Mbed-TLS/mbedtls/releases/download/mbedtls-$MbedTlsVersion/mbedtls-$MbedTlsVersion.tar.bz2"
$MbedTlsSha256 = "64cd73842cdc05e101172f7b437c65e7312e476206e1dbfd644433d11bc56327"

if (-not $MbedTlsSourceDir) {
    $TarPath = Join-Path $CacheDir "mbedtls-$MbedTlsVersion.tar.bz2"
    $ExtractDir = Join-Path $CacheDir "mbedtls-$MbedTlsVersion"
    if (-not (Test-Path $TarPath)) {
        Write-Host "[build-bootstrap] Downloading mbed TLS $MbedTlsVersion..."
        Invoke-WebRequest -Uri $MbedTlsUrl -OutFile $TarPath
    }
    $ActualSha = (Get-FileHash -Path $TarPath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($ActualSha -ne $MbedTlsSha256) {
        throw "mbed TLS SHA-256 mismatch: expected $MbedTlsSha256, got $ActualSha"
    }
    if (-not (Test-Path (Join-Path $ExtractDir "CMakeLists.txt"))) {
        Write-Host "[build-bootstrap] Extracting mbed TLS $MbedTlsVersion..."
        tar -xjf $TarPath -C $CacheDir
    }
    $MbedTlsSourceDir = $ExtractDir
}

# Locate CMake (prefer PATH, fallback to Visual Studio BuildTools bundled CMake)
$CmakeExe = (Get-Command cmake.exe -ErrorAction SilentlyContinue | Select-Object -First 1).Source
if (-not $CmakeExe) {
    $Candidates = @(
        "C:\Program Files (x86)\Microsoft Visual Studio\18\BuildTools\Common7\IDE\CommonExtensions\Microsoft\CMake\CMake\bin\cmake.exe",
        "C:\Program Files (x86)\Microsoft Visual Studio\2022\BuildTools\Common7\IDE\CommonExtensions\Microsoft\CMake\CMake\bin\cmake.exe",
        "C:\Program Files\Microsoft Visual Studio\2022\Community\Common7\IDE\CommonExtensions\Microsoft\CMake\CMake\bin\cmake.exe"
    )
    $CmakeExe = $Candidates | Where-Object { Test-Path $_ } | Select-Object -First 1
}
if (-not $CmakeExe) {
    throw "cmake.exe not found in PATH or Visual Studio BuildTools"
}

$Artifacts = @{}
foreach ($Arch in $Arches) {
    $CmakeArch = if ($Arch -eq "x64") { "x64" } elseif ($Arch -eq "x86") { "Win32" } else { throw "Unsupported arch: $Arch" }
    $BuildDir = Join-Path $BuildRoot $Arch
    $CmakeArgs = @(
        "-S", $Root,
        "-B", $BuildDir,
        "-A", $CmakeArch,
        "-DTIKU_USE_MBEDTLS=ON",
        "-DTIKU_MBEDTLS_DIR=$MbedTlsSourceDir"
    )
    if ($SpkiPinPrimary) { $CmakeArgs += "-DTIKU_SPKI_PIN_PRIMARY=$SpkiPinPrimary" }
    if ($SpkiPinBackup) { $CmakeArgs += "-DTIKU_SPKI_PIN_BACKUP=$SpkiPinBackup" }
    if ($ManifestPubKeyHex) { $CmakeArgs += "-DTIKU_MANIFEST_ED25519_PUBKEY_HEX=$ManifestPubKeyHex" }

    Write-Host "[build-bootstrap] Configuring $Arch..."
    & $CmakeExe @CmakeArgs
    if ($LASTEXITCODE -ne 0) { throw "CMake configure failed for $Arch" }

    Write-Host "[build-bootstrap] Building Release $Arch..."
    & $CmakeExe --build $BuildDir --config Release --target TikuBootstrap --parallel
    if ($LASTEXITCODE -ne 0) { throw "CMake build failed for $Arch" }

    $BuiltExe = Join-Path $BuildDir "Release\TikuBootstrap.exe"
    $OutName = "TikuBootstrap-$Arch.exe"
    $OutExe = Join-Path $DistDir $OutName
    Copy-Item -Force $BuiltExe $OutExe

    if ($CodeSignPfx) {
        Write-Host "[build-bootstrap] Authenticode signing $OutName..."
        signtool sign /fd SHA256 /f $CodeSignPfx /p $CodeSignPassword /tr $TimestampUrl /td SHA256 $OutExe
        if ($LASTEXITCODE -ne 0) { throw "signtool failed for $OutName" }
    }

    $Hash = (Get-FileHash -Path $OutExe -Algorithm SHA256).Hash.ToLowerInvariant()
    $Size = (Get-Item $OutExe).Length
    $Artifacts[$Arch] = @{
        filename = $OutName
        urlPath  = "/downloads/tiku-bootstrap/windows/$Arch/$Version/$OutName"
        sha256   = $Hash
        size     = $Size
    }
    Write-Host "[build-bootstrap] Built $OutName ($Size bytes, sha256=$Hash)"
}

$ManifestObj = [ordered]@{
    version     = $Version
    channel     = $Channel
    minVersion  = $MinVersion
    publishedAt = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
    x64         = $Artifacts["x64"]
    x86         = $Artifacts["x86"]
}
$ManifestPath = Join-Path $DistDir "manifest.json"
$ManifestObj | ConvertTo-Json -Depth 4 | Set-Content -Path $ManifestPath -Encoding UTF8
Write-Host "[build-bootstrap] Wrote $ManifestPath"

if ($ManifestPrivKeyPath) {
    $SignScript = Join-Path $Root "tools\sign-manifest.mjs"
    node $SignScript sign --manifest $ManifestPath --key $ManifestPrivKeyPath --out "$ManifestPath.sig"
    if ($LASTEXITCODE -ne 0) { throw "Ed25519 manifest signing failed" }
}
