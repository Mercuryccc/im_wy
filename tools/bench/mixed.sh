#!/usr/bin/env bash
# 混合压测：500 人各两个终端，同时聊天、上报已读、搜索、传文件、用 AI，im-worker 同时做缩略图、抽正文、建索引（mixed.js），
# 每隔一阵记一次 im-server、im-worker 的内存和协程数、数据库连接、Redis 键、队列积压。
# 用法：bash tools/bench/mixed.sh <数据目录> [秒数，默认 600] [搜索用的消息条数，默认 1000000]。前提和 server.sh 一样，也会清空开发环境的数据。
# 压多重用环境变量调：mixed.js 开头的 SEND_EVERY 等几个，和 WORK_EVERY（多少秒给 im-worker 一张图片，默认 2）。
# 一小时以上的另外看各项用量有没有一直涨（.github/workflows/soak.yml）。
set -euo pipefail
seconds=${2:-600}
[[ $seconds =~ ^[1-9][0-9]*$ ]] || { echo "用法：mixed.sh <数据目录> [秒数] [消息条数]" >&2; exit 1; }
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
mkdir -p "$1"
# 编译时加进一个看协程数的口子，见 imserver_stats.go.txt；产品里没有
printf '{"Replace": {"%s/server/cmd/imserver/bench_stats.go": "%s/imserver_stats.go.txt"}}' "$(cd "$here/../.." && pwd)" "$here" > "$1/overlay.json"
export GOFLAGS="-overlay=$(cd "$1" && pwd)/overlay.json"
# shellcheck source=server.sh
source "$here/server.sh" "$1" "${3:-1000000}"
SERVE_STATS=127.0.0.1:18091 WORKER_STATS=127.0.0.1:18092

scalar() { mysql_run <<< "$1"; }
stop_all() {
  kill "${sampler_pid:-}" "${upload_pid:-}" "${notes_pid:-}" 2>/dev/null || true
  cleanup
}
trap stop_all EXIT

# sample：打印一行现在的用量，和 columns 一一对应
columns='秒 im-server内存MB im-server堆MB im-server协程 im-server打开的文件 im-worker内存MB im-worker堆MB im-worker协程 MySQL连接 Redis键 RabbitMQ积压 等着发出的任务 整机CPU%'
sample() {
  local s w cpu busy
  cpu=$(awk '/^cpu / { print $2 + $3 + $4 + $7 + $8 + $9, $2 + $3 + $4 + $5 + $6 + $7 + $8 + $9 }' /proc/stat)
  busy=$(awk '{ d = $4 - $2; printf "%.0f", (d > 0 ? ($3 - $1) * 100 / d : 0) }' <<< "${last_cpu:-$cpu} $cpu")
  last_cpu=$cpu
  s=$(curl -fsS "http://$SERVE_STATS") w=$(curl -fsS "http://$WORKER_STATS")
  echo "$((SECONDS - began))" "$(rss "$serve_pid")" "$((${s#* } >> 20))" "${s% *}" "$(ls "/proc/$serve_pid/fd" | wc -l)" \
    "$(rss "$worker_pid")" "$((${w#* } >> 20))" "${w% *}" \
    "$(scalar "SELECT COUNT(*) FROM information_schema.processlist WHERE user = 'im'")" \
    "$(compose exec -T redis sh -c 'redis-cli -a "$REDIS_PASSWORD" --no-auth-warning dbsize' | tr -dc 0-9)" \
    "$(curl -fsS -K - <<< "user = \"im:$(value RABBITMQ_PASSWORD)\"
url = http://127.0.0.1:15672/api/queues" | jq '[.[].messages // 0] | add // 0')" \
    "$(scalar "SELECT COUNT(*) FROM outbox")" "$busy"
}
rss() { awk '/^VmRSS/ { print int($2 / 1024) }' "/proc/$1/status"; }
# quiet_sample：压测前后各记一次，CPU 取这两秒的
quiet_sample() {
  last_cpu=
  sample > /dev/null
  sleep 2
  sample >> "$dir/samples"
}
sampler() {
  while sleep "$1"; do sample >> "$dir/samples" || true; done
}

# start_all：清空、造数、建索引，起 im-server、im-worker 和假的模型服务
start_all() {
  prepare
  ulimit -n 65536
  "$dir/bench" messages-sql -n "$messages" | mysql_run
  scalar "UPDATE conversations SET max_seq = $messages; UPDATE conversation_members SET read_seq = $messages; ANALYZE TABLE messages" > /dev/null
  compose up -d --build --wait elasticsearch >&2
  (cd "$root/server" && go build -o "$dir/imctl" ./cmd/imctl)
  IM_ES_PASSWORD=$(value ELASTIC_PASSWORD)
  export IM_ES_PASSWORD IM_ES_URL=http://127.0.0.1:9200
  "$dir/bench" ai-model -listen 127.0.0.1:18090 -first 1s -speed 40 2> "$dir/model.log" &
  model_pid=$!
  scalar "INSERT INTO ai_providers (id, name, kind, base_url, models, max_concurrency, timeout_s, enabled, created_at, updated_at, updated_by)
      VALUES (1, 'bench', 'intranet', 'http://127.0.0.1:18090/v1', JSON_ARRAY('fake'), 50, 30, TRUE, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3), 1);
    INSERT INTO ai_routes (feature, primary_model, selectable_models, allow_public, public_scope, public_dept_ids, updated_at, updated_by)
      VALUES ('writing', '1:fake', JSON_ARRAY(), FALSE, 'depts', JSON_ARRAY(), UTC_TIMESTAMP(3), 1)"
  IM_BENCH_STATS=$SERVE_STATS start_serve
  wait_ready
  IM_BENCH_STATS=$WORKER_STATS "$dir/imserver" worker >> "$dir/worker.log" 2>&1 &
  worker_pid=$!
  "$dir/imctl" search reindex > "$dir/reindex.log" || { tail -n 20 "$dir/reindex.log"; exit 1; }
}

# outage.sh 只要上面这些函数
[[ ${BASH_SOURCE[0]} == "$0" ]] || return 0

start_all
echo "### 混合压测：1000 个终端，同时聊天、已读、搜索、传文件、用 AI，$seconds 秒"
echo
began=$SECONDS
echo "$columns" > "$dir/samples"
quiet_sample
sampler "$((seconds >= 3600 ? 60 : 10))" &
sampler_pid=$!
# 给 im-worker 的活：图片做缩略图，文本文件抽正文、进搜索和知识库
every=${WORK_EVERY:-2}
"$dir/bench" upload -kind image -n "$((seconds / every))" -every "${every}s" "$dir" > "$dir/upload.log" 2>&1 &
upload_pid=$!
"$dir/bench" upload -kind text -n "$((seconds / every / 3))" -every "$((every * 3))s" "$dir" > "$dir/notes.log" 2>&1 &
notes_pid=$!
load=()
for v in SEND_EVERY SEARCH_EVERY FILE_EVERY FILE_KB NOTICE_EVERY AI_USERS AI_PAUSE; do
  [[ -z ${!v:-} ]] || load+=(-e "$v=${!v}")
done
docker run --rm --network host --ulimit nofile=65536:65536 "${load[@]}" -v "$bench/mixed.js:/mixed.js:ro" -v "$dir:/data:ro" -e ADDR="$ADDR" -e SECONDS="$seconds" \
  "$K6_IMAGE" run --quiet --log-format raw /mixed.js 2> "$dir/mixed.log" | tee "$dir/mixed.md" || true
grep -q '合起来：达标' "$dir/mixed.md" || { head -c 3000 "$dir/mixed.log" >&2; failed=1; }
wait "$upload_pid" || { cat "$dir/upload.log"; failed=1; }
wait "$notes_pid" || { cat "$dir/notes.log"; failed=1; }

begin=$(now)
left=-1
for _ in $(seq 60); do
  left=$(scalar "SELECT (SELECT COUNT(*) FROM outbox) + (SELECT COUNT(*) FROM blobs WHERE thumb_status = 'pending' OR text_status = 'pending')")
  [[ $left == 0 ]] && break
  sleep 1
done
kill "$sampler_pid"
quiet_sample
dead=$(scalar "SELECT COUNT(*) FROM dead_tasks")
echo "- 压完又过 $((($(now) - begin) / 1000)) 秒，异步任务还剩 $left 个，死信 $dead 个：$([[ $left == 0 && $dead == 0 ]] && echo 达标 || echo '**不达标**')"
[[ $left == 0 && $dead == 0 ]] || failed=1
echo
"$dir/bench" resources "$dir/samples" || failed=1
exit "$failed"
