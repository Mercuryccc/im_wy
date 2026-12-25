#!/usr/bin/env bash
# 开放接口 curl 示例：给一个人发文字、文件和卡片，再更新卡片。需要 bash 和 curl，不需要 jq。
#
# 环境变量同 im_open.py：IM_URL、IM_CA（根证书文件）、IM_APP_ID、IM_APP_SECRET、IM_EMPLOYEE_NO。
# Windows 的 curl 默认要查吊销列表，内网证书没有：在 ~/.curlrc 里写一行 ssl-revoke-best-effort。
# 密钥、令牌和请求体都从标准输入交给 curl，不出现在命令行里，别的用户用 ps 看不到。
set -euo pipefail
: "${IM_URL:?}" "${IM_CA:?}" "${IM_APP_ID:?}" "${IM_APP_SECRET:?}" "${IM_EMPLOYEE_NO:?}"
IM_URL=${IM_URL%/}
TOKEN=

# request 方法 路径 curl配置 [curl 参数…]：打印响应体；不是 2xx 时把响应写到标准错误并返回 1。
request() {
  local method=$1 path=$2 config=$3 out code
  shift 3
  out=$(printf '%s\n' "${TOKEN:+header = \"Authorization: Bearer $TOKEN\"}" "$config" |
    curl -sS --max-time 60 --cacert "$IM_CA" -K - -X "$method" -w '\n%{http_code}' "$@" "$IM_URL/open/v1$path")
  code=${out##*$'\n'} out=${out%$'\n'*}
  [[ $code == 2* ]] || { echo "$method $path 失败：$code $out" >&2; return 1; }
  printf '%s\n' "$out"
}

# call 方法 路径 JSON：换行改成空格。curl 按行读配置，留着换行的话，后面几行会被当成 curl 的选项。
call() {
  local json=${3//$'\n'/ }
  json=${json//\\/\\\\}
  request "$1" "$2" "data-binary = \"${json//\"/\\\"}\"" -H 'Content-Type: application/json'
}

# field 名称：从标准输入的 JSON 里取一个字段（文字或数字），只适合这里的简单响应；正式脚本请用 jq。
field() { sed -E "s/.*\"$1\":\"?([^\",}]*).*/\1/"; }

# send 类型 内容：发给 $USER_ID，打印消息 ID。重试时要用同一个 request_id，才不会重复发出。
# 内容要是合法的 JSON：日志、文件名这类外来的文字先转换，例如 "{\"text\":$(jq -Rs . < 日志文件)}"。
send() {
  call POST /messages "{\"request_id\":\"demo-$(date +%s)-$RANDOM$RANDOM\",\"to\":{\"type\":\"user\",\"id\":$USER_ID},\"kind\":\"$1\",\"content\":$2}" | field message_id
}

TOKEN=$(call POST /auth/token "{\"app_id\":\"$IM_APP_ID\",\"app_secret\":\"$IM_APP_SECRET\"}" | field access_token)
USER_ID=$(call POST /contacts/users/resolve "{\"id_type\":\"employee_no\",\"values\":[\"$IM_EMPLOYEE_NO\"]}" | field user_id)
[[ $USER_ID != null ]] || { echo "找不到工号 $IM_EMPLOYEE_NO，或不在应用的可见范围内" >&2; exit 1; }

send text '{"text":"夜间全量备份完成：db-01，耗时 42 分钟"}'

report=$(mktemp)
trap 'rm -f "$report"' EXIT
echo "db-01 正常" > "$report"
FILE_ID=$(request POST /files 'form = "name=夜间备份报告.txt"' -F "file=@$report" --max-time 300 | field file_id)
send file "{\"file\":{\"id\":$FILE_ID}}"

MESSAGE_ID=$(send card '{"title":"数据库主机磁盘使用率","status":{"text":"严重","tone":"bad"},"fields":[{"label":"主机","value":"db-01"}],"buttons":[{"text":"查看详情","url":"https://monitor.example.local/alert/123"}]}')
call PUT "/cards/$MESSAGE_ID" '{"card":{"title":"数据库主机磁盘使用率","status":{"text":"已恢复","tone":"ok"},"fields":[{"label":"主机","value":"db-01"}]}}' > /dev/null
echo "全部发出，卡片 $MESSAGE_ID"
