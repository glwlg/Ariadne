$ErrorActionPreference = 'Stop'
$workspace = Split-Path -Parent $PSScriptRoot
$sdk = Join-Path $env:USERPROFILE '.codex\tools\dotnet-sdk-8.0\dotnet.exe'
if (-not (Test-Path -LiteralPath $sdk)) { $sdk = (Get-Command dotnet -ErrorAction Stop).Source }

function Invoke-Check([string]$Name, [scriptblock]$Run) {
    Write-Output "Checking $Name"
    & $Run
    if ($LASTEXITCODE -ne 0) { throw "$Name failed with exit code $LASTEXITCODE" }
}

Push-Location $workspace
try {
    Invoke-Check 'backend, native UI, isolated setup upgrade and shortcut repair' { go test -count=1 . ./cmd/... ./internal/... }
    Invoke-Check 'native screenshot regression tests' {
        & $sdk run --project native/Fancun.CaptureHost.Tests/Fancun.CaptureHost.Tests.csproj -c Release
    }
    Invoke-Check 'iPhone input, drag, IPC and status regression tests' {
        & $sdk run --project native/Fancun.iPhoneControl.Tests/Fancun.iPhoneControl.Tests.csproj -c Release
    }
    Write-Output 'Release verification passed.'
} finally {
    Pop-Location
}
