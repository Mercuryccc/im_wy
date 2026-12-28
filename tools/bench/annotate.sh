#!/usr/bin/env bash
# 把压测结果按“### ”分段写成 GitHub Actions 的注释：不登录也能在运行页面看到，运行摘要要登录才看得到。
# 用法：annotate.sh <结果文件>。一步最多 10 条，多出来的几段并进最后一条。
set -euo pipefail
[[ -s $1 ]] || exit 0
awk '
  function flush() { if (body != "") printf "::notice title=%s::%s\n", title, body; body = "" }
  /^### / && n < 9 { flush(); n++; title = substr($0, 5); gsub(/[:,]/, " ", title); next }
  { gsub(/%/, "%25"); body = body $0 "%0A" }
  BEGIN { title = "压测结果" }
  END { flush() }' "$1"
