param(
    [string]$GoExe = "go",
    [string]$Output = "bin\phplsp.exe",
    [switch]$Release
)

$ErrorActionPreference = "Stop"

if (-not (Get-Command -Name $GoExe -CommandType Application -ErrorAction SilentlyContinue)) {
    throw "Go not found. Add Go to PATH or pass -GoExe with the path to go.exe."
}

$env:CGO_ENABLED = "1"
if (-not $env:CC) {
    if (Get-Command zig -ErrorAction SilentlyContinue) {
        $env:CC = "zig cc"
        $env:CXX = "zig c++"
    }
}

$outDir = Split-Path -Parent $Output
if ($outDir -and -not (Test-Path $outDir)) {
    New-Item -ItemType Directory -Path $outDir -Force | Out-Null
}

Write-Host "Building $Output with $GoExe (CC='$env:CC')..."
$buildOptions = @()
if ($Release) {
    $buildOptions = @("-trimpath", "-buildvcs=false", "-ldflags=-s -w")
}
& $GoExe build @buildOptions -o $Output ./cmd/phplsp
if ($LASTEXITCODE -ne 0) {
    exit $LASTEXITCODE
}
Write-Host "Build succeeded: $Output"
