#!/usr/bin/env pwsh
<#
.SYNOPSIS
  一键构建（build.sh 的 PowerShell 版）：安装前端依赖 → 构建前端 → 编译 Go → 测试 → 安装 AI skill
.EXAMPLE
  pwsh ./build.ps1                # 全部执行；skill 装到当前工作区（不询问）
  pwsh ./build.ps1 -Scope global  # skill 装到全局 ~/.agents/skills
  pwsh ./build.ps1 -Scope ask     # 和终端里一样询问装到哪里
  pwsh ./build.ps1 -Scope none    # 跳过 skill 安装
  pwsh ./build.ps1 -SkipWeb -SkipTests   # 只编译后端
#>
param(
    [ValidateSet('workspace', 'global', 'ask', 'none')]
    [string]$Scope = 'workspace',
    [switch]$SkipWeb,
    [switch]$SkipTests
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
# 原生命令的非零退出码统一由下面的 Assert-LastExit 处理（7.4+ 的这个偏好变量关掉，行为在各版本一致）
$PSNativeCommandUseErrorActionPreference = $false

# Go / npm 输出的是 UTF-8 中文，中文 Windows 的控制台默认 gb2312 会乱码
try { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8 } catch { }
$OutputEncoding = [System.Text.Encoding]::UTF8

Set-Location $PSScriptRoot
$BIN = if ($env:OS -eq 'Windows_NT') { 'wordbox.exe' } else { 'wordbox' }

function Step([string]$Title) { Write-Host "▸ $Title" -ForegroundColor Cyan }
function Assert-LastExit([string]$What) {
    if ($LASTEXITCODE -ne 0) { throw "$What 失败（exit code $LASTEXITCODE）" }
}

try {
    # Windows 上 wordbox.exe 若还在运行（比如 serve 没关），go build 会因为文件被占用而失败
    $running = Get-Process -Name 'wordbox' -ErrorAction SilentlyContinue
    if ($running) { throw "wordbox.exe 正在运行（PID $($running.Id -join ', ')），先停掉再构建" }

    if (-not $SkipWeb) {
        Step '前端'
        Push-Location web
        try {
            & npm install --no-audit --no-fund
            Assert-LastExit 'npm install'
            & npm run build
            Assert-LastExit 'npm run build'
        } finally {
            Pop-Location
        }
    }

    Step '后端'
    & go build -o $BIN ./cmd/wordbox
    Assert-LastExit 'go build'

    if (-not $SkipTests) {
        Step '测试'
        & go test ./...
        Assert-LastExit 'go test'
    }

    if ($Scope -ne 'none') {
        Step "安装 skill（$Scope）"
        # 需要一个 API token（从 ./data/config.json 读）；没有就跳过：先启动一次服务生成，再执行 wordbox skill install
        & (Join-Path $PSScriptRoot $BIN) skill install --scope $Scope
        if ($LASTEXITCODE -ne 0) {
            Write-Host "  ⚠ skill 未安装：需要 token。先 `$env:WORDBOX_PASSWORD='...'; ./$BIN 启动一次生成 data/config.json，再执行 ./$BIN skill install" -ForegroundColor Yellow
        }
    }

    Write-Host ''
    Write-Host "完成。启动：`$env:WORDBOX_PASSWORD='你的密码'; ./$BIN    （AI 用的 token：./$BIN token）" -ForegroundColor Green
} catch {
    Write-Host ''
    Write-Host "✗ $($_.Exception.Message)" -ForegroundColor Red
    exit 1
}
