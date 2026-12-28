#!/usr/bin/env bash
# 用真实的 imserver 压测：1000 个终端的消息延迟、服务端重启后的重连；大群里同时上报已读；50 人同时用 AI（模型服务是假的）；1 万个缩略图任务、
# 大量 Office 文档排队时的消息延迟；杀掉 worker、重启 RabbitMQ 后任务不丢不重；全量重建搜索索引和知识库，再经搜索接口查询。
# 用法：bash tools/bench/server.sh <数据目录> [重建和搜索用的消息条数，默认 1000000] [文件库里的文本文件份数，默认 2500]。
# 环境变量 ES_HEAP 是 Elasticsearch 的堆，默认 1g；1000 万条时用 4g。需要 Linux、Docker、make、Go；会清空本机
# deploy/compose.dev.yml 起的 MySQL、Redis、RabbitMQ、Elasticsearch 里的数据，所以只在 CI 或专门的测试机上运行，
# 要先设 IM_BENCH_WIPE=1 表示知道。
set -euo pipefail

K6_IMAGE=grafana/k6:2.4.0
ADDR=127.0.0.1:18080
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
bench=$root/tools/bench
[[ ${IM_BENCH_WIPE:-} == 1 ]] || { echo "会清空开发环境的数据，确认后加上 IM_BENCH_WIPE=1 再运行" >&2; exit 1; }
messages=${2:-1000000} files=${3:-2500}
[[ $# -ge 1 && $# -le 3 && $messages =~ ^[1-9][0-9]*$ && $files =~ ^[1-9][0-9]*$ ]] || { echo "用法：server.sh <数据目录> [消息条数] [文件份数]" >&2; exit 1; }
mkdir -p "$1"
dir=$(cd "$1" && pwd)

compose() { docker compose -f "$root/deploy/compose.dev.yml" --env-file "$root/deploy/dev.env" "$@"; }
value() { sed -n "s/^$1=//p" "$root/deploy/dev.env"; }
now() { date +%s%3N; }
# 口令取自容器自己的环境变量，不出现在命令行里
mysql_run() { compose exec -T mysql sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql -uroot --default-character-set=utf8mb4 -N im'; }

cleanup() {
  kill "${serve_pid:-}" "${worker_pid:-}" "${timing_pid:-}" "${model_pid:-}" 2>/dev/null || true
  wait 2>/dev/null || true
}
trap cleanup EXIT

# 实测没达标时记下来，后面的照样测完，最后再以失败退出
failed=0
report() { "$dir/bench" chat-report "$@" || failed=1; }
# too_slow <bench judge 的输出……>：机器太慢时，在结果最后再写一遍
too_slow() { ! grep -q '机器太慢' "$@" || printf '\n**机器太慢，快慢没有判定**\n'; }

prepare() {
  make -s -C "$root" deploy/dev.env
  compose down -v
  compose up -d --wait mysql redis rabbitmq
  (cd "$root/server" && go build -o "$dir/imserver" ./cmd/imserver)
  (cd "$bench" && go build -o "$dir/bench" .)
  mkdir -p "$dir/data/keys"
  head -c 32 /dev/urandom | base64 > "$dir/data/keys/kek"
  export IM_HTTP_ADDR=$ADDR IM_DATA_DIR=$dir/data IM_REDIS_ADDR=127.0.0.1:6379
  IM_MYSQL_DSN="im:$(value MYSQL_PASSWORD)@tcp(127.0.0.1:3306)/im"
  IM_REDIS_PASSWORD=$(value REDIS_PASSWORD)
  IM_RABBITMQ_URL="amqp://im:$(value RABBITMQ_PASSWORD)@127.0.0.1:5672/"
  export IM_MYSQL_DSN IM_REDIS_PASSWORD IM_RABBITMQ_URL
  "$dir/imserver" migrate
  "$dir/bench" seed "$dir"
  mysql_run < "$dir/seed.sql"
  chmod 755 "$dir" && chmod 644 "$dir/devices.json" "$dir/unit.json" # k6 容器里是另一个用户；令牌只在这个临时库里有效
}

start_serve() {
  "$dir/imserver" serve >> "$dir/serve.log" 2>&1 &
  serve_pid=$!
}

stop_serve() {
  kill "$serve_pid"
  wait "$serve_pid" 2>/dev/null || true
}

wait_ready() {
  for _ in $(seq 600); do
    curl -fsS -o /dev/null "http://$ADDR/readyz" 2>/dev/null && return
    sleep 0.05
  done
  echo "imserver 30 秒内没有就绪" >&2
  return 1
}

# log_statements：之后新建的连接把每条语句记进 mysql.slow_log。语句摘要（performance_schema）里没有预处理语句，而服务端都用它。
log_statements() {
  scalar "SET GLOBAL log_output = 'TABLE'; SET GLOBAL long_query_time = 0; SET GLOBAL slow_query_log = ON"
}

# search_usage：MySQL 从磁盘读的页数和 Elasticsearch 到现在为止的合并、GC 毫秒数，压测前后各取一次
search_usage() {
  scalar "SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME = 'Innodb_buffer_pool_reads'"
  compose exec -T elasticsearch sh -c 'curl -s -u "elastic:$ELASTIC_PASSWORD" "http://127.0.0.1:9200/_nodes/stats/indices,jvm"' |
    jq '.nodes[] | .indices.merges.total_time_in_millis, ([.jvm.gc.collectors[].collection_time_in_millis] | add)'
}

# mysql_report：压测期间最花时间的语句（慢查询日志，见 log_statements），和复核搜索结果的语句在这份数据上的执行计划
mysql_report() {
  echo "| MySQL 语句（按总用时） | 次数 | 平均 | P95 | 最长 | 平均扫描行数 | 总用时 |"
  echo "| --- | --- | --- | --- | --- | --- | --- |"
  # 语句里有二进制的 ID，先取出 sqlc 写在开头的名字再转成文字
  scalar "SET GLOBAL slow_query_log = OFF; WITH n AS (SELECT COALESCE(CONVERT(IF(sql_text LIKE '%-- name: %',
        SUBSTRING_INDEX(SUBSTRING_INDEX(sql_text, '-- name: ', -1), ' ', 1), REPLACE(REPLACE(LEFT(sql_text, 60), '|', ' '), '\n', ' ')) USING utf8mb4), '其他') AS name,
      TIME_TO_SEC(query_time) * 1000 + MICROSECOND(query_time) / 1000 AS ms, rows_examined
      FROM mysql.slow_log WHERE db = 'im' AND sql_text NOT IN ('Close stmt', 'Ping', 'Quit')),
    r AS (SELECT *, PERCENT_RANK() OVER (PARTITION BY name ORDER BY ms) AS p FROM n)
    SELECT CONCAT('| ', name, ' | ', COUNT(*), ' | ', ROUND(AVG(ms), 1), ' 毫秒 | ', ROUND(MAX(IF(p <= 0.95, ms, 0)), 1), ' 毫秒 | ',
      ROUND(MAX(ms), 1), ' 毫秒 | ', ROUND(AVG(rows_examined)), ' | ', ROUND(SUM(ms) / 1000, 1), ' 秒 |')
    FROM r GROUP BY name ORDER BY SUM(ms) DESC LIMIT 8"
  # 语句取自 server/queries/im.sql，换上 10 号用户能看到的最新 50 条消息
  local ids sql
  ids=$(scalar "SET SESSION group_concat_max_len = 100000; SELECT GROUP_CONCAT('0x', HEX(id)) FROM (SELECT m.id FROM messages m FORCE INDEX (idx_messages_created)
    JOIN conversation_members cm ON cm.conv_id = m.conv_id AND cm.user_id = 10 ORDER BY m.created_at DESC LIMIT 50) x")
  sql=$(sed -n '/^-- name: SearchableMessages /,/;$/p' "$root/server/queries/im.sql" | grep -v '^--' |
    sed "s/sqlc.embed(m)/m.*/; s/sqlc.arg(user_id)/10/; s/sqlc.slice(ids)/$ids/")
  printf '\n复核 50 条搜索结果的执行计划：\n\n```\n'
  echo "EXPLAIN ANALYZE $sql" | mysql_run | sed 's/\\n/\n/g' | sed -E 's/0x[0-9A-Fa-f]{32}/#/g; s/(#,?){3,}/#…/g'
  printf '```\n'
}

# restart_serve <信号>：停掉 imserver 再马上启动，记下各个时刻。
restart_serve() {
  local killed started
  killed=$(now)
  kill -s "$1" "$serve_pid"
  wait "$serve_pid" 2>/dev/null || true
  started=$(now)
  start_serve
  wait_ready
  echo "$1 $killed $started $(now)" >> "$dir/restarts"
}

# k6_run <秒数> <输出文件> [chat.js 的其他变量，如 READ_CONV=1……]
k6_run() {
  local extra=()
  for v in "${@:3}"; do extra+=(-e "$v"); done
  docker run --rm --network host --ulimit nofile=65536:65536 -v "$bench/chat.js:/chat.js:ro" -v "$dir:/data:ro" \
    -e WS_URL="ws://$ADDR/ws" -e SECONDS="$1" -e SEND_EVERY=20 "${extra[@]}" \
    "$K6_IMAGE" run --quiet --log-format raw /chat.js > "$2.out" 2> "$2"
}

# mixed.sh 只要上面这些函数
[[ ${BASH_SOURCE[0]} == "$0" ]] || return 0

prepare
ulimit -n 65536
start_serve
wait_ready

echo "### 1000 个终端，平均每秒 50 条消息，60 秒"
echo
k6_run 60 "$dir/steady.log" || { tail -c 3000 "$dir/steady.log"; exit 1; }
report "$dir/steady.log"

echo
echo "### 运行中重启 imserver 两次：先正常停止，再直接杀掉"
echo
rm -f "$dir/restarts"
k6_run 60 "$dir/restart.log" &
k6_pid=$!
sleep 20
restart_serve TERM
sleep 15
restart_serve KILL
wait "$k6_pid" || { tail -c 3000 "$dir/restart.log"; exit 1; }
report -restarts "$dir/restarts" "$dir/restart.log"

scalar() { mysql_run <<< "$1"; }

# read_storm <会话 ID> <输出文件> [chat.js 的其他变量]：大群里同时上报已读，平时的聊天照常
read_storm() {
  local before
  before=$(serve_cpu)
  k6_run 60 "$2" "READ_CONV=$1" "${@:3}" || { tail -c 3000 "$2"; exit 1; }
  report "$2"
  echo "- 这一分钟 imserver 用了 $(awk -v a="$before" -v b="$(serve_cpu)" 'BEGIN { printf "%.0f", b - a }') 秒 CPU（$(nproc) 核）"
}
serve_cpu() { awk -v hz="$(getconf CLK_TCK)" '{ print ($14 + $15) / hz }' "/proc/$serve_pid/stat"; }

echo
echo "### 大群里同时上报已读，平时的聊天照常，各 60 秒"
echo
echo "500 人的群，每人两个终端："
echo
read_storm 1 "$dir/reads.log"
echo
echo "1000 人的全单位部门群，每人一个终端："
echo
for _ in $(seq 60); do # imserver 启动后自己建的
  unit=$(scalar "SELECT c.id FROM conversations c JOIN conversation_members m ON m.conv_id = c.id AND m.status = 'active'
    WHERE c.dept_id = 1 GROUP BY c.id HAVING COUNT(*) = 1000")
  [[ -n $unit ]] && break
  sleep 1
done
[[ -n $unit ]] || { echo "一分钟后还没有 1000 人的部门群"; exit 1; }
read_storm "$unit" "$dir/unit.log" DEVICES=/data/unit.json SEND_EVERY=10 # 只有一半的人发消息，各发得勤一倍

echo
echo "### 50 人同时用 AI：假的模型服务 1 秒出第一个字、每秒 40 字，多出来的是我方花的时间"
echo
"$dir/bench" ai-model -listen 127.0.0.1:18090 -first 1s -speed 40 2> "$dir/model.log" &
model_pid=$!
scalar "INSERT INTO ai_providers (id, name, kind, base_url, models, max_concurrency, timeout_s, enabled, created_at, updated_at, updated_by)
    VALUES (1, 'bench', 'intranet', 'http://127.0.0.1:18090/v1', JSON_ARRAY('fake'), 50, 30, TRUE, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3), 1);
  INSERT INTO ai_routes (feature, primary_model, selectable_models, allow_public, public_scope, public_dept_ids, updated_at, updated_by)
    VALUES ('writing', '1:fake', JSON_ARRAY(), FALSE, 'depts', JSON_ARRAY(), UTC_TIMESTAMP(3), 1)"
"$dir/bench" ai -url "http://$ADDR" -n 50 -rounds 3 "$dir" || failed=1
kill "$model_pid" && { wait "$model_pid" 2>/dev/null || true; }

# ---- 异步任务：缩略图 ----

pending() { scalar "SELECT COUNT(*) FROM blobs WHERE thumb_status = 'pending'"; }
start_worker() {
  "$dir/imserver" worker >> "$dir/worker.log" 2>&1 &
  worker_pid=$!
}
stop_worker() {
  kill -s "$1" "$worker_pid"
  wait "$worker_pid" 2>/dev/null || true
}
# still_queued：还有任务在排队才有意义，否则这一步什么都没测到。
still_queued() {
  local n
  n=$(pending)
  echo "- $1：还有 $n 个任务没做完"
  ((n > 0)) || { echo "任务已经做完，这一步没有测到，请加大任务数" >&2; exit 1; }
}

echo
echo "### 空闲时任务多久做完"
echo
start_worker
sleep 3
"$dir/bench" upload -n 100 -width 64 -every 100ms "$dir"
sleep 3
scalar "SELECT CONCAT('- 从提交到做完（小图，处理本身几毫秒）：平均 ', ROUND(AVG(ms)), ' 毫秒，最长 ', ROUND(MAX(ms)), ' 毫秒，共 ', COUNT(*), ' 个')
  FROM (SELECT TIMESTAMPDIFF(MICROSECOND, f.created_at, t.created_at) / 1000 AS ms
        FROM files f JOIN blobs b ON b.id = f.blob_id JOIN blobs t ON t.id = b.thumb_blob_id) x"
stop_worker TERM

echo
echo "### 1 万个转换任务排队时的消息延迟，60 秒"
echo
"$dir/bench" upload -n 10000 "$dir"
still_queued "启动 worker 前"
start_worker
k6_run 60 "$dir/busy.log" || { tail -c 3000 "$dir/busy.log"; exit 1; }
report "$dir/busy.log"
still_queued "压测结束时"

echo
echo "### 处理到一半杀掉 worker 两次、重启 RabbitMQ 一次"
echo
stop_worker KILL
start_worker
sleep 5
still_queued "第一次杀掉、重启后"
compose stop -t 30 rabbitmq
"$dir/bench" upload -n 50 "$dir" # RabbitMQ 停着时提交的任务留在 outbox
compose up -d --wait rabbitmq
sleep 5
still_queued "RabbitMQ 重启后"
stop_worker KILL
start_worker
for _ in $(seq 300); do
  [[ $(pending) == 0 && $(scalar "SELECT COUNT(*) FROM outbox") == 0 ]] && break
  sleep 2
done

total=10150 # 100 + 10000 + 50
read -r ready thumbs finished dead <<< "$(scalar "SELECT
  (SELECT COUNT(*) FROM blobs WHERE sha256 IS NOT NULL AND thumb_status = 'ready'),
  (SELECT COUNT(*) FROM blobs WHERE sha256 IS NULL),
  (SELECT COUNT(*) FROM task_done WHERE kind = 'file.thumbnail'),
  (SELECT COUNT(*) FROM dead_tasks)")"
echo "- 提交 $total 个任务：有缩略图的图片 $ready 张，缩略图 $thumbs 份，记为完成 $finished 个，死信 $dead 个"
if [[ "$ready $thumbs $finished $dead" == "$total $total $total 0" ]]; then
  echo "- 不丢、不重复生效：达标"
else
  echo "- **不达标**：有任务丢了或重复生效"
  failed=1
fi
on_disk=$(find "$dir/data/blobs" -type f | wc -l)
echo "- 磁盘上的文件 $on_disk 个，数据库里登记 $((ready + thumbs)) 个；多出来的是写完文件、提交前被杀留下的，没有记录引用"

echo
echo "### 大量 Office 文档排队转换时的消息延迟，60 秒"
echo
documents=2000 # 每份约 8000 字，一次只转一份；CI 上 300 份不到 60 秒就转完了，要多到转不完
unconverted() { scalar "SELECT COUNT(*) FROM blobs WHERE preview_status IN ('queued', 'converting')"; }
stop_worker TERM
stop_serve
compose up -d --build --wait gotenberg >&2
curl -fsS -o /dev/null --retry 60 --retry-delay 2 --retry-all-errors http://127.0.0.1:3000/health
export IM_GOTENBERG_URL=http://127.0.0.1:3000
start_serve
wait_ready
"$dir/bench" upload -kind docx -n "$documents" "$dir"
start_worker
k6_run 60 "$dir/office.log" || { tail -c 3000 "$dir/office.log"; exit 1; }
report "$dir/office.log"
left=$(unconverted)
broken=$(scalar "SELECT COUNT(*) FROM blobs WHERE preview_status IN ('failed', 'timeout')")
echo "- 压测期间转好 $((documents - left - broken)) 份，还有 $left 份在排队，转换失败 $broken 份"
if ((broken > 0 || left == 0 || left == documents)); then
  echo "- **没有测到**：要一直在转、压测结束时还没转完，也没有失败的；已经转完的请加大份数"
  exit 1
fi
# 剩下的不转了，免得占着后面几步的 CPU
stop_worker TERM
compose exec -T rabbitmq rabbitmqctl -q purge_queue im.file.preview >&2
compose stop gotenberg

echo
echo "### 往文件库存文本文件，抽取正文"
echo
start_worker
"$dir/bench" upload -kind text -n "$files" "$dir"
begin=$(now)
for _ in $(seq 900); do
  [[ $(scalar "SELECT COUNT(*) FROM blobs WHERE text_status = 'pending'") == 0 ]] && break
  sleep 2
done
texts=$(scalar "SELECT COUNT(*) FROM files f JOIN blobs b ON b.id = f.blob_id WHERE f.name LIKE '%.txt' AND b.text_status = 'ready'")
echo "- 传完后又过 $((($(now) - begin) / 1000)) 秒，抽好 $texts 份"
((texts == files)) || { echo "- **不达标**：应有 $files 份"; failed=1; }

echo
echo "### 全量重建时从 MySQL 读消息"
echo
scalar "TRUNCATE TABLE messages" # 压测发的消息会和下面的序号冲突
"$dir/bench" messages-sql -n "$messages" | mysql_run
scalar "ANALYZE TABLE messages" > /dev/null # 统计信息在后台更新，不知道什么时候完成；先更新好，执行计划才和长期运行时一样
begin=$(now)
rows=$(scalar "SELECT conv_id, seq, HEX(id), sender_id, kind, created_at, recalled_at, content_text FROM messages ORDER BY conv_id, seq" | wc -l)
echo "- 一条连接按主键顺序读出 $rows 条，用时 $((($(now) - begin) / 1000)) 秒"

echo
echo "### 全量重建搜索索引，再经接口搜索，60 秒（Elasticsearch 刚启动）"
echo
stop_serve
stop_worker TERM
scalar "UPDATE conversations SET max_seq = $messages" # 接着造的消息往后编号
compose up -d --build --wait elasticsearch >&2
(cd "$root/server" && go build -o "$dir/imctl" ./cmd/imctl)
IM_ES_PASSWORD=$(value ELASTIC_PASSWORD)
export IM_ES_PASSWORD IM_ES_URL=http://127.0.0.1:9200
log_statements
# 知识库里一份文件是一份文档
indexed() { compose exec -T elasticsearch sh -c 'curl -fsS -u "elastic:$ELASTIC_PASSWORD" "http://127.0.0.1:9200/$1/_count"' sh "$1" | jq .count; }
# search_round：全量重建，再搜 60 秒。k6 → 转发 → imserver → 转发 → Elasticsearch：记下搜索在服务端各处的用时，
# 见 timing.go。im-worker 和重建不经过它。打分时 im-server、im-worker 都停着：它们自己占着的 CPU，不能算成机器慢。
search_round() {
  local begin kb reads0 merge0 gc0 reads merge gc top_pid
  "$dir/bench" timing -api "127.0.0.1:18081=http://$ADDR" -es "127.0.0.1:19200=$IM_ES_URL" "$dir/timing.md" 2> "$dir/timing.log" &
  timing_pid=$!
  start_worker
  IM_ES_URL=http://127.0.0.1:19200 start_serve
  wait_ready
  begin=$(now)
  "$dir/imctl" search reindex > "$dir/reindex.log" || { tail -n 20 "$dir/reindex.log"; exit 1; }
  echo "- 重建用时 $((($(now) - begin) / 1000)) 秒"
  kb=$(indexed im-kb)
  echo "- 索引里有消息 $(indexed im-msg) 条、文件 $(indexed im-file) 份、知识库 $kb 份"
  ((kb >= files)) || { echo "- **不达标**：知识库应至少有 $files 份"; failed=1; }
  echo
  scalar "TRUNCATE TABLE mysql.slow_log"
  read -r -d '' reads0 merge0 gc0 < <(search_usage) || true
  # 压测进行到一半时各进程的 CPU，取 20 秒平均；100% 是一个核
  (sleep 20 && LC_ALL=C top -b -d 20 -n 2 -w 200) > "$dir/top.log" &
  top_pid=$!
  docker run --rm --network host -v "$bench/search.js:/search.js:ro" -v "$dir:/data:ro" -e ADDR=127.0.0.1:18081 \
    "$K6_IMAGE" run --quiet /search.js 2> "$dir/search.log" > "$dir/search.md" || true
  kill "$timing_pid" && wait "$timing_pid" || { cat "$dir/timing.log" >&2; failed=1; }
  stop_serve || true
  stop_worker TERM || true
  "$dir/bench" score "$dir/score"
  "$dir/bench" judge "$dir/score" "$dir/search.md" | tee -a "$dir/judged.md" || { tail -c 3000 "$dir/search.log" >&2; failed=1; }
  echo
  cat "$dir/timing.md"
  echo
  mysql_report
  echo
  read -r -d '' reads merge gc < <(search_usage) || true
  echo "- 压测期间 MySQL 从磁盘读 $((reads - reads0)) 页；Elasticsearch 合并用时 $(((merge - merge0) / 1000)) 秒，GC $((gc - gc0)) 毫秒"
  wait "$top_pid" || true
  echo "- 压测中途各进程的 CPU（$(nproc) 核，一个核是 100%）：$(awk '/^top -/ { n++; k = 0 } n == 2 && $1 ~ /^[0-9]+$/ && k++ < 8 { printf "%s%s %s%%", (k > 1 ? "，" : ""), $12, $9 }' "$dir/top.log")"
}

"$dir/bench" score "$dir/score"
search_round
echo
# 同一个 Elasticsearch 再来一次：只有第一次慢，是它自己刚启动；两次开头都慢，是新索引没热
echo "### 再重建一次，再经接口搜索，60 秒（Elasticsearch 已经跑过上一段）"
echo
log_statements # 上一段汇总时关掉了
search_round

too_slow "$dir/judged.md"
exit "$failed"
