#!/usr/bin/env bash
# 检查开发环境里的 Elasticsearch：版本与 IK 插件一致，中文分词正常。先运行 make deps-up，再运行 bash deploy/elasticsearch/check.sh。
# 口令取自 deploy/dev.env，不打印、不出现在命令行参数里。
set -euo pipefail

env_file=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)/dev.env
value() { sed -n "s/^$1=//p" "$env_file"; }
die() { echo "不通过：$*" >&2; exit 1; }

# es <路径> [JSON]：请求 Elasticsearch，返回响应正文。口令和正文都从标准输入给 curl（Windows 上中文参数会被转码）。
es() {
  {
    printf 'user = "elastic:%s"\n' "$(value ELASTIC_PASSWORD)"
    [[ -z ${2:-} ]] || printf 'data = "%s"\n' "${2//\"/\\\"}"
  } | curl -sS --fail-with-body --max-time 30 -H 'Content-Type: application/json' -K - "http://127.0.0.1:9200$1"
}

want=$(value ES_VERSION)
got=$(es / | sed -n 's/.*"number" *: *"\([^"]*\)".*/\1/p')
[[ $got == "$want" ]] || die "Elasticsearch 版本是 ${got}，应为 $want"
ik=$(es '/_cat/plugins?h=component,version' | awk '$1 == "analysis-ik" { print $2 }')
[[ $ik == "$want" ]] || die "IK 插件版本是“${ik}”，应为 $want"
echo "版本：Elasticsearch ${got}，IK $ik"

# tokens <分词器> <文字>：分出的词，空格分隔。
tokens() {
  es /_analyze "{\"analyzer\":\"$1\",\"text\":\"$2\"}" | grep -oE '"token":"[^"]*"' | cut -d'"' -f4 | paste -sd' '
}

text=中华人民共和国国歌
smart=$(tokens ik_smart $text)
echo "ik_smart：$smart"
[[ $smart == "中华人民共和国 国歌" ]] || die "ik_smart 应分成“中华人民共和国 国歌”"
max=$(tokens ik_max_word $text)
echo "ik_max_word：$max"
for w in 中华人民共和国 中华 人民 共和国 国歌; do
  [[ " $max " == *" $w "* ]] || die "ik_max_word 里没有“${w}”"
done
echo "通过"
