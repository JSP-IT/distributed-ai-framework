#Requires -Version 5.1
#Requires -RunAsAdministrator
<#
.SYNOPSIS
  Installs the node agent on this computer as a Windows service that starts when you say so.
.DESCRIPTION
  Run it yourself, as an administrator, next to daf-agent.exe. It asks before it changes anything, contacts no other
  computer and does not start the service: the owner first reads the configuration and accepts the consent.
#>
[CmdletBinding(SupportsShouldProcess, ConfirmImpact = 'High')]
param([string]$Program = (Join-Path $PSScriptRoot 'daf-agent.exe'))

$ErrorActionPreference = 'Stop'
$name = 'daf-agent'
$folder = Join-Path $env:ProgramFiles 'daf-agent'
$data = Join-Path $env:ProgramData 'daf-agent'
$target = Join-Path $folder 'daf-agent.exe'

function Invoke-Checked([string]$File, [string[]]$Arguments) {
    & $File @Arguments
    if ($LASTEXITCODE -ne 0) { throw "$File failed with code $LASTEXITCODE" }
}

if (-not (Test-Path $Program)) { throw "Cannot find $Program" }
if (Get-Service $name -ErrorAction SilentlyContinue) { throw 'The service exists already. To update it, stop it and replace the program.' }
if (-not $PSCmdlet.ShouldProcess($env:COMPUTERNAME, "Install the node agent to $folder and its settings to $data")) { return }

New-Item -ItemType Directory -Force $folder, $data, (Join-Path $data 'data') | Out-Null
Copy-Item $Program $target

# The service gets an account of its own, with no rights elsewhere.
Invoke-Checked sc.exe @('create', $name, 'binPath=', "`"$target`" run", 'start=', 'delayed-auto', 'obj=', "NT SERVICE\$name", 'DisplayName=', 'Distributed AI Framework node agent')
Invoke-Checked sc.exe @('failure', $name, 'reset=', '86400', 'actions=', 'restart/10000/restart/60000/restart/60000')

# Other users of the computer must not read the node's private key. SYSTEM and administrators are named by their
# identifiers, because their names depend on the language of Windows.
Invoke-Checked icacls.exe @($data, '/inheritance:r', '/grant:r', '*S-1-5-18:(OI)(CI)F', '*S-1-5-32-544:(OI)(CI)F', "NT SERVICE\${name}:(OI)(CI)M")

if (-not (Test-Path (Join-Path $data 'agent.yaml'))) { Invoke-Checked $target @('init') }

Write-Host @"

Installed. Next, in this window:
  1. notepad "$data\agent.yaml"         set the controller, the limits and the consent
  2. & "$target" check                  see what this computer would report
  3. & "$target" enroll                 with a token from the administrator
  4. Start-Service $name
Remove it with uninstall.ps1.
"@
