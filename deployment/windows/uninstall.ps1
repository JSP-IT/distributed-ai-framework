#Requires -Version 5.1
#Requires -RunAsAdministrator
<#
.SYNOPSIS
  Removes the node agent, its settings and its key from this computer.
#>
[CmdletBinding(SupportsShouldProcess, ConfirmImpact = 'High')]
param([switch]$KeepSettings)

$ErrorActionPreference = 'Stop'
$name = 'daf-agent'
if (-not $PSCmdlet.ShouldProcess($env:COMPUTERNAME, 'Remove the node agent')) { return }

if (Get-Service $name -ErrorAction SilentlyContinue) {
    Stop-Service $name
    & sc.exe delete $name
    if ($LASTEXITCODE -ne 0) { throw "sc.exe failed with code $LASTEXITCODE" }
}
$folders = @(Join-Path $env:ProgramFiles 'daf-agent')
if (-not $KeepSettings) { $folders += Join-Path $env:ProgramData 'daf-agent' }
$folders | Where-Object { Test-Path $_ } | ForEach-Object { Remove-Item -Recurse -Force $_ }
Write-Host 'Removed. Ask an administrator to revoke the node in the console.'
