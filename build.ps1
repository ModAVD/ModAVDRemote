# Builds out\modavd-remote.exe. Needs Go (https://go.dev/dl/); the version is in go.mod.
$ErrorActionPreference = 'Stop'
if (-not (Get-Command go -ErrorAction SilentlyContinue)) { throw 'Go is not installed / 未安装 Go: https://go.dev/dl/' }
Push-Location $PSScriptRoot
$before = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
try {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = 'windows', 'amd64', '0'
    go build -trimpath -ldflags '-s -w' -o out\modavd-remote.exe .
    if ($LASTEXITCODE) { throw 'The build failed / 构建失败' }
} finally {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $before
    Pop-Location
}
Get-Item (Join-Path $PSScriptRoot 'out\modavd-remote.exe')
