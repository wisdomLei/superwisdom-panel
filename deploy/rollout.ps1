#Requires -RunAsAdministrator
<#
.SYNOPSIS
  在 192.0.2.10 上更新 Atlas Console，并确保 nginx 入口目录已就绪。

.DESCRIPTION
  1. 如 nginx 主配置缺少 atlas.d include，则备份后补齐并重启 Atlas.Nginx；
  2. 备份现有 atlas-console.exe 与服务 XML；
  3. 补齐 -nginx-* 和 -ingress-domain 启动参数（已存在则跳过）；
  4. 只重启 Atlas.Console，然后检查 /api/healthz。
  不会重启整机，也不会触碰 Atlas.SampleApp 的数据。

.PARAMETER BinaryPath
  新版 atlas-console.exe 的路径，默认取仓库 bin\atlas-console.exe。

.PARAMETER IngressDomain
  Atlas 入口域名，例如 atlas.example.com；部署时按实际环境传入。

.PARAMETER SkipNginxSetup
  跳过 nginx include 检查，只更新控制台。
#>
param(
    [string]$BinaryPath = (Join-Path $PSScriptRoot '..\bin\atlas-console.exe'),
    [string]$IngressDomain = 'atlas.example.com',
    [switch]$SkipNginxSetup
)

$ErrorActionPreference = 'Stop'

$consoleDir = 'C:\ProgramData\Atlas\console'
$xmlPath = Join-Path $consoleDir 'atlas-console-service.xml'
$exePath = Join-Path $consoleDir 'atlas-console.exe'
$nginxExe = 'C:\nginx\nginx.exe'
$nginxPrefix = 'C:\nginx'
$nginxConf = 'C:\nginx\conf\nginx.conf'
$sitesDir = 'C:\nginx\conf\atlas.d'
$nginxArgs = @(
    '-nginx-exe', "`"$nginxExe`"",
    '-nginx-conf', "`"$nginxConf`"",
    '-nginx-sites-dir', "`"$sitesDir`"",
    '-nginx-cert', '"C:/nginx/certs/wildcard.atlas.example.com.pem"',
    '-nginx-key', '"C:/nginx/certs/wildcard.atlas.example.com-key.pem"',
    '-ingress-domain', $IngressDomain
) -join ' '

function Assert-Elevated {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw '需要以管理员身份运行。'
    }
}

function Write-Backup([string]$path) {
    if (Test-Path -LiteralPath $path) {
        $backup = $path + '.bak-' + (Get-Date -Format 'yyyyMMdd-HHmmss')
        Copy-Item -LiteralPath $path -Destination $backup
        Write-Host "backup: $backup"
    }
}

function Test-NginxConfig {
    & $nginxExe -p $nginxPrefix -c 'conf/nginx.conf' -t
    if ($LASTEXITCODE -ne 0) { throw 'nginx -t failed' }
}

Assert-Elevated
if (-not (Test-Path -LiteralPath $BinaryPath)) {
    throw "找不到新版二进制：$BinaryPath"
}

if (-not $SkipNginxSetup) {
    New-Item -ItemType Directory -Force -Path $sitesDir | Out-Null
    $confText = [System.IO.File]::ReadAllText($nginxConf)
    if ($confText -notmatch 'atlas\.d/\*\.conf') {
        Write-Backup $nginxConf
        $pattern = '(?m)^([ \t]*include[ \t]+C:/nginx/conf/sample-app\.conf;)'
        if ($confText -notmatch $pattern) {
            throw '未找到 sample-app include，拒绝自动修改 nginx.conf。'
        }
        $confText = [regex]::Replace(
            $confText,
            $pattern,
            "`$1`r`n    include       C:/nginx/conf/atlas.d/*.conf;",
            1
        )
        [System.IO.File]::WriteAllText(
            $nginxConf,
            $confText,
            (New-Object System.Text.UTF8Encoding($false))
        )
        Test-NginxConfig
        Restart-Service Atlas.Nginx -Force
        Write-Host 'nginx: include added and Atlas.Nginx restarted'
    } else {
        Test-NginxConfig
        Write-Host 'nginx: atlas.d include already present'
    }
}

Write-Backup $xmlPath
Write-Backup $exePath

[xml]$xml = [System.IO.File]::ReadAllText($xmlPath)
$arguments = [string]$xml.service.arguments
$updatedArguments = $arguments
if ($updatedArguments -notmatch '-nginx-sites-dir') {
    $updatedArguments = $updatedArguments.TrimEnd() + ' ' + $nginxArgs
} elseif ($updatedArguments -notmatch '-ingress-domain') {
    $updatedArguments = $updatedArguments.TrimEnd() + ' -ingress-domain ' + $IngressDomain
}
if ($updatedArguments -ne $arguments) {
    $xml.service.arguments = $updatedArguments
    $settings = New-Object System.Xml.XmlWriterSettings
    $settings.Encoding = New-Object System.Text.UTF8Encoding($false)
    $settings.Indent = $true
    $writer = [System.Xml.XmlWriter]::Create($xmlPath, $settings)
    try { $xml.Save($writer) } finally { $writer.Close() }
    Write-Host 'console: nginx arguments updated'
}

Stop-Service Atlas.Console -Force
$deadline = (Get-Date).AddSeconds(20)
while ((Get-Service Atlas.Console).Status -ne 'Stopped' -and (Get-Date) -lt $deadline) {
    Start-Sleep -Milliseconds 300
}
Copy-Item -LiteralPath $BinaryPath -Destination $exePath -Force
Start-Service Atlas.Console
$deadline = (Get-Date).AddSeconds(30)
while ((Get-Service Atlas.Console).Status -ne 'Running' -and (Get-Date) -lt $deadline) {
    Start-Sleep -Milliseconds 300
}
Start-Sleep -Seconds 2

$health = Invoke-WebRequest 'http://127.0.0.1:32684/api/healthz' -UseBasicParsing
Write-Host "console: $($health.Content)"
Get-Service Atlas.Console, Atlas.Nginx, Atlas.SampleApp | Format-Table Name, Status
