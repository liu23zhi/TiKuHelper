[CmdletBinding()]
param(
    [string]$Fqbn = 'CH55xDuino:mcs51:ch552:clock=24internal,usb_settings=user148,bootloader_pin=p36',
    [string]$BuildPath = ''
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'

$sketchDirectory = Split-Path -Parent $PSScriptRoot
$sketchFiles = @(Get-ChildItem -LiteralPath $sketchDirectory -Filter '*.ino' -File)
if ($sketchFiles.Count -ne 1) {
    throw "Expected exactly one .ino sketch in '$sketchDirectory'."
}
$sketch = $sketchFiles[0]

$arduinoCli = Get-Command arduino-cli -ErrorAction SilentlyContinue
if ($null -eq $arduinoCli) {
    throw 'arduino-cli was not found in PATH.'
}
$python = Get-Command python -ErrorAction SilentlyContinue
if ($null -eq $python) {
    throw 'python was not found in PATH.'
}

if ([string]::IsNullOrWhiteSpace($BuildPath)) {
    $BuildPath = Join-Path $sketchDirectory 'build\export'
}
$BuildPath = [System.IO.Path]::GetFullPath($BuildPath)
New-Item -ItemType Directory -Path $BuildPath -Force | Out-Null
$hexToBin = Join-Path $PSScriptRoot 'hex_to_bin.py'
if (-not (Test-Path -LiteralPath $hexToBin -PathType Leaf)) {
    throw "HEX converter was not found: $hexToBin"
}

& $arduinoCli.Source compile --clean --fqbn $Fqbn --build-path $BuildPath $sketchDirectory
if ($LASTEXITCODE -ne 0) {
    throw "arduino-cli compile failed with exit code $LASTEXITCODE."
}

$builtHexFiles = @(Get-ChildItem -LiteralPath $BuildPath -Filter '*.hex' -File |
    Where-Object { $_.Name -notlike '*with_bootloader*' })
if ($builtHexFiles.Count -ne 1) {
    throw "Expected one compiled HEX file in '$BuildPath', found $($builtHexFiles.Count)."
}

# Match Arduino's CH552 export naming while keeping both files next to the sketch.
$hexOutput = Join-Path $sketchDirectory ($sketch.Name + '.ch552.hex')
$binOutput = [System.IO.Path]::ChangeExtension($hexOutput, '.bin')
Copy-Item -LiteralPath $builtHexFiles[0].FullName -Destination $hexOutput -Force

& $python.Source $hexToBin $hexOutput $binOutput
if ($LASTEXITCODE -ne 0) {
    throw "HEX to BIN conversion failed with exit code $LASTEXITCODE."
}

Write-Output "HEX: $hexOutput"
Write-Output "BIN: $binOutput"
