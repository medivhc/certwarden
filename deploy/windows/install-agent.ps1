#Requires -RunAsAdministrator
<#
.SYNOPSIS
  Install warden-agent as a native Windows service.

.DESCRIPTION
  Creates C:\ProgramData\certwarden, copies the agent binary and config,
  tightens the ACL so only SYSTEM and Administrators can read keys, then
  registers and starts the certwarden-agent service.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File deploy\windows\install-agent.ps1 `
    -Binary .\warden-agent.exe
#>
param(
    [Parameter(Mandatory = $true)]
    [string]$Binary,

    [string]$Config = "",
    [string]$InstallDir = "$env:ProgramData\certwarden",
    [string]$ServiceName = "certwarden-agent"
)

$ErrorActionPreference = "Stop"

function Assert-Administrator {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw "Run this script from an elevated (Administrator) PowerShell prompt."
    }
}

Assert-Administrator

if (-not (Test-Path -LiteralPath $Binary)) {
    throw "agent binary not found: $Binary"
}

$targetExe = Join-Path $InstallDir "warden-agent.exe"
$targetConfig = Join-Path $InstallDir "agent.yaml"

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
New-Item -ItemType Directory -Force -Path (Join-Path $InstallDir "agent-state") | Out-Null
New-Item -ItemType Directory -Force -Path (Join-Path $InstallDir "certs") | Out-Null

Copy-Item -LiteralPath $Binary -Destination $targetExe -Force

if ($Config -ne "") {
    if (-not (Test-Path -LiteralPath $Config)) {
        throw "config not found: $Config"
    }
    Copy-Item -LiteralPath $Config -Destination $targetConfig -Force
} elseif (-not (Test-Path -LiteralPath $targetConfig)) {
    $example = Join-Path $PSScriptRoot "agent.example.yaml"
    if (-not (Test-Path -LiteralPath $example)) {
        throw "no --Config supplied and $example is missing"
    }
    Copy-Item -LiteralPath $example -Destination $targetConfig
    Write-Host "installed example config at $targetConfig; edit server_url before enrolling" -ForegroundColor Yellow
}

# Remove inherited access and grant only SYSTEM/Administrators. Private keys
# live under agent-state and certs, so this must happen before enrollment.
& icacls.exe $InstallDir /inheritance:r | Out-Null
& icacls.exe $InstallDir /grant:r "SYSTEM:(OI)(CI)F" "Administrators:(OI)(CI)F" | Out-Null
if ($LASTEXITCODE -ne 0) { throw "icacls failed for $InstallDir" }

Write-Host "installing service $ServiceName"
& $targetExe service install --config $targetConfig
if ($LASTEXITCODE -ne 0) { throw "service install failed (is $ServiceName already installed?)" }

& $targetExe service start
if ($LASTEXITCODE -ne 0) { throw "service start failed" }

& $targetExe service status
Write-Host ""
Write-Host "Next steps:" -ForegroundColor Cyan
Write-Host "  1. edit $targetConfig (server_url, agent_name, hooks)"
Write-Host "  2. $targetExe enroll --config $targetConfig --token <token>"
Write-Host "  3. $targetExe service stop; $targetExe service start"
