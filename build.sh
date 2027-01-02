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
# 需要一个 API token（从 ./data/config.json 读）；没有就跳过：先启动一次服务生成，再执行 wordbox skill install
if [ "${SKIP_SKILL:-}" = "1" ]; then
  echo "  跳过（SKIP_SKILL=1）"
elif "./$BIN" skill install; then
  :
else
  echo "  ⚠ skill 未安装：需要 token。先 WORDBOX_PASSWORD=... ./$BIN 启动一次生成 data/config.json，再执行 ./$BIN skill install"
fi

echo
echo "完成。启动：WORDBOX_PASSWORD=你的密码 ./$BIN    （AI 用的 token：./$BIN token）"
