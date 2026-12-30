param(
    [string]$GoExe = "go",
    [switch]$SyncVersion
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$client = Join-Path $root "editors\vscode"
$binDir = Join-Path $root "bin"
$stage = Join-Path $binDir ("vsix-stage-" + [Guid]::NewGuid().ToString("N"))
$dist = Join-Path $root "dist"
$tools = Join-Path $binDir "vsix-tools\node_modules"
$node = Join-Path $tools "node-win-x64\bin\node.exe"
$vsce = Join-Path $tools "@vscode\vsce\vsce"
$esbuild = Join-Path $tools "@esbuild\win32-x64\esbuild.exe"

function Invoke-ReleaseTool {
    param([string]$Tool, [string[]]$Arguments)
    & $Tool @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$Tool failed (exit code $LASTEXITCODE)" }
}

Push-Location $root
try {
    if ($env:OS -ne "Windows_NT" -or $env:PROCESSOR_ARCHITECTURE -ne "AMD64") {
        throw "Use a Windows x64 build host for win32-x64."
    }
    New-Item -ItemType Directory -Path $stage | Out-Null
    New-Item -ItemType Directory -Path $dist -Force | Out-Null
    $server = Join-Path $stage "bin\phplsp.exe"
    & "$PSScriptRoot\build.ps1" -GoExe $GoExe -Output $server -Release
    if ($LASTEXITCODE -ne 0) { throw "Server build failed" }
    $identity = & $server --version
    if ($identity -notmatch '^phplsp (\d+\.\d+\.\d+)$') { throw "Invalid server identity: $identity" }
    $version = $Matches[1]

    # Keep packaging tools outside the extension and its runtime dependencies.
    $pins = [ordered]@{ "@vscode/vsce" = "4.1.1"; "node-win-x64" = "22.22.0"; "@esbuild/win32-x64" = "0.25.12" }
    foreach ($name in $pins.Keys) {
        $meta = Join-Path $tools "$name/package.json"
        if (!(Test-Path -LiteralPath $meta) -or (Get-Content $meta -Raw | ConvertFrom-Json).version -ne $pins[$name]) {
            $packages = foreach ($key in $pins.Keys) { "$key@$($pins[$key])" }
            Invoke-ReleaseTool npm.cmd (@("install", "--prefix", (Split-Path $tools), "--no-save", "--ignore-scripts", "--no-package-lock", "--no-audit", "--no-fund") + $packages)
            break
        }
    }

    Set-Location $client
    if ($SyncVersion) {
        Invoke-ReleaseTool npm.cmd @("version", $version, "--allow-same-version", "--no-git-tag-version", "--ignore-scripts")
    }
    if (!(Test-Path -LiteralPath "node_modules\vscode-languageclient")) {
        Invoke-ReleaseTool npm.cmd @("ci", "--ignore-scripts", "--no-audit", "--no-fund")
    }
    $check = @'
const manifest = require('./package.json');
const lock = require('./package-lock.json');
if ([manifest.version, lock.version, lock.packages[''].version].some(v => v !== process.argv[1])) {
    throw Error('Version mismatch. Review ServerVersion and run package-vsix.ps1 -SyncVersion.');
}
for (const [name, dep] of Object.entries(lock.packages)) {
    if (name && !dep.dev && require('./' + name + '/package.json').version !== dep.version) {
        throw Error('Dependency mismatch in ' + name + '. Run npm ci.');
    }
}
'@
    Invoke-ReleaseTool $node @("-e", $check, $version)
    Copy-Item -LiteralPath "package.json", "icon.png", "README.md", "CHANGELOG.md", "THIRD_PARTY_NOTICES.txt" -Destination $stage
    Copy-Item -LiteralPath (Join-Path $root "LICENSE") -Destination $stage
    Invoke-ReleaseTool $esbuild @("extension.js", "--bundle", "--platform=node", "--format=cjs", "--target=node18", "--external:vscode", "--minify", "--outfile=$stage\extension.js")

    Set-Location $stage
    $file = Join-Path $dist "phplsp-client-$version-win32-x64.vsix"
    Invoke-ReleaseTool $node @($vsce, "package", "--target", "win32-x64", "--no-dependencies", "--out", $file)
    Get-FileHash -LiteralPath $file -Algorithm SHA256 | Format-List Path, Hash
} finally {
    Pop-Location
    if (Test-Path -LiteralPath $stage) {
        $item = Get-Item -LiteralPath $stage
        if ($item.Parent.FullName -eq $binDir -and $item.Name -match '^vsix-stage-[0-9a-f]{32}$' -and !$item.LinkType) {
            Remove-Item -LiteralPath $item.FullName -Recurse -Force
        }
    }
}
