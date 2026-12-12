#Requires -RunAsAdministrator
<#
.SYNOPSIS
  Stop, unregister, and optionally delete the warden-agent Windows service.
#>
param(
    [string]$InstallDir = "$env:ProgramData\certwarden",
    [switch]$RemoveFiles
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

$agent = Join-Path $InstallDir "warden-agent.exe"
if (Test-Path -LiteralPath $agent) {
    & $agent service stop
    & $agent service uninstall
} else {
    # Fallback when the binary was already removed.
    & sc.exe stop certwarden-agent | Out-Null
    & sc.exe delete certwarden-agent | Out-Null
}

if ($RemoveFiles) {
    if (Test-Path -LiteralPath $InstallDir) {
        Remove-Item -LiteralPath $InstallDir -Recurse -Force
        Write-Host "removed $InstallDir"
    }
} else {
    Write-Host "service removed; state and certificates kept under $InstallDir"
}
