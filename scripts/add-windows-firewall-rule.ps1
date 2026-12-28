# Lets one address reach ModelTurnstile through the Windows firewall.
# Run it in PowerShell as an administrator. Running it again replaces the old rule.
param(
    [Parameter(Mandatory = $true)]
    [string]$ClientAddress,

    [int]$Port = 8081
)

$ErrorActionPreference = "Stop"
$ruleName = "ModelTurnstile"

Get-NetFirewallRule -DisplayName $ruleName -ErrorAction SilentlyContinue | Remove-NetFirewallRule

New-NetFirewallRule `
    -DisplayName $ruleName `
    -Direction Inbound `
    -Action Allow `
    -Protocol TCP `
    -LocalPort $Port `
    -RemoteAddress $ClientAddress `
    -Profile Private | Out-Null

Write-Host "Done. Only $ClientAddress can reach port $Port, and only on private networks."
