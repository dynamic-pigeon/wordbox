#!/usr/bin/env bash
# 一键构建：安装前端依赖 → 构建前端 → 编译 Go → 安装 AI skill
set -euo pipefail
cd "$(dirname "$0")"

case "$(uname -s)" in
  MINGW*|MSYS*|CYGWIN*) BIN=wordbox.exe ;;
  *) BIN=wordbox ;;
esac

echo "▸ 前端"
(cd web && npm install --no-audit --no-fund && npm run build)

echo "▸ 后端"
go build -o "$BIN" ./cmd/wordbox

echo "▸ 测试"
go test ./...

echo "▸ 安装 skill（默认装到当前工作区 ./.agents/skills；终端里会询问，非交互环境默认工作区）"
"./$BIN" skill install

echo
echo "完成。启动：./$BIN"
