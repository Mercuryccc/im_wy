#!/usr/bin/env bash
# 用真实的 imserver 压测：1000 个终端的消息延迟、服务端重启后的重连。
# 用法：bash tools/bench/server.sh <数据目录>。需要 Linux、Docker、make、Go；会清空本机 deploy/compose.dev.yml 起的 MySQL、
# Redis、RabbitMQ 里的数据，所以只在 CI 或专门的测试机上运行，要先设 IM_BENCH_WIPE=1 表示知道。
set -euo pipefail

K6_IMAGE=grafana/k6:2.4.0
ADDR=127.0.0.1:18080
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
bench=$root/tools/bench
[[ ${IM_BENCH_WIPE:-} == 1 ]] || { echo "会清空开发环境的数据，确认后加上 IM_BENCH_WIPE=1 再运行" >&2; exit 1; }
[[ $# == 1 ]] || { echo "用法：server.sh <数据目录>" >&2; exit 1; }
mkdir -p "$1"
dir=$(cd "$1" && pwd)

compose() { docker compose -f "$root/deploy/compose.dev.yml" --env-file "$root/deploy/dev.env" "$@"; }
value() { sed -n "s/^$1=//p" "$root/deploy/dev.env"; }
now() { date +%s%3N; }
# 口令取自容器自己的环境变量，不出现在命令行里
mysql_run() { compose exec -T mysql sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql -uroot --default-character-set=utf8mb4 -N im'; }

cleanup() {
  kill "${serve_pid:-}" "${worker_pid:-}" 2>/dev/null || true
  wait 2>/dev/null || true
}
trap cleanup EXIT

# 实测没达标时记下来，后面的照样测完，最后再以失败退出
failed=0
report() { "$dir/bench" chat-report "$@" || failed=1; }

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
  chmod 755 "$dir" && chmod 644 "$dir/devices.json" # k6 容器里是另一个用户；令牌只在这个临时库里有效
}

start_serve() {
  "$dir/imserver" serve >> "$dir/serve.log" 2>&1 &
  serve_pid=$!
}

wait_ready() {
  for _ in $(seq 600); do
    curl -fsS -o /dev/null "http://$ADDR/readyz" 2>/dev/null && return
    sleep 0.05
  done
  echo "imserver 30 秒内没有就绪" >&2
  return 1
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

# k6_run <秒数> <输出文件>
k6_run() {
  docker run --rm --network host --ulimit nofile=65536:65536 -v "$bench/chat.js:/chat.js:ro" -v "$dir:/data:ro" \
    -e WS_URL="ws://$ADDR/ws" -e SECONDS="$1" -e SEND_EVERY=20 \
    "$K6_IMAGE" run --quiet --log-format raw /chat.js > "$2.out" 2> "$2"
}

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

exit "$failed"
