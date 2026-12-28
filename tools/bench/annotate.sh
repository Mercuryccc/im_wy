#!/usr/bin/env bash
# 把压测结果写成 GitHub Actions 的注释：不登录也能在运行页面看到，运行摘要要登录才看得到。用法：annotate.sh <结果文件>。
# 机器太慢、快慢没有判定的（见 score.go），标题里也写明。GitHub 一条注释只留前 4096 个字节，一步最多 10 条：短的几段（“### ”开头）合成一条，长的在行尾拆开。
set -euo pipefail
[[ -s $1 ]] || exit 0
# LC_ALL=C：length 按字节数
LC_ALL=C awk '
  # 装不下这一行、或者装不下马上开始的这一整段，就另起一条
  function put(line, need) {
    if (size > 0 && size + need > 4000) { n++; size = 0 }
    if (size == 0) title[n] = name
    if (unsure) slow[n] = 1
    size += length(line) + 1
    gsub(/%/, "%25", line)
    body[n] = body[n] line "%0A"
  }
  function flush(  i) {
    for (i = 1; i <= k; i++) put(part[i], i == 1 && total <= 4000 ? total : length(part[i]) + 1)
    k = total = unsure = 0
  }
  BEGIN { name = "压测结果"; n = 1 }
  /^### / { flush(); name = substr($0, 5); gsub(/[:,%]/, " ", name) }
  /^- 合起来.*机器太慢/ { unsure = 1 }
  { part[++k] = $0; total += length($0) + 1 }
  END {
    flush()
    for (i = 1; i <= n && i <= 10; i++) {
      if (slow[i]) title[i] = title[i] "（机器太慢，快慢没有判定）"
      if (i == 10 && n > 10) title[i] = title[i] "（后面还有 " n - 10 " 条没有写出来，看运行摘要）"
      printf "::notice title=%s::%s\n", title[i], body[i]
    }
  }' "$1"
