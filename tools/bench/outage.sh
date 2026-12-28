#!/usr/bin/env bash
# 压测中逐个停掉 MySQL、Redis、RabbitMQ、Elasticsearch：各直接杀掉、停 30 秒再起来，1000 个终端照常聊天（outage.js），
# 看哪些功能受影响、多久恢复、消息丢没丢。应当怎样见 README.md。
# 用法：bash tools/bench/outage.sh <数据目录>，约 10 分钟。前提和 server.sh 一样，也会清空开发环境的数据。
set -euo pipefail
[[ $# == 1 ]] || { echo "用法：outage.sh <数据目录>" >&2; exit 1; }
# shellcheck source=mixed.sh
source "$(dirname "${BASH_SOURCE[0]}")/mixed.sh" "$1" 600 100000
SLOT=120 # 每个服务占多少秒：停 30 秒，其余留给启动和恢复

indexed() { compose exec -T elasticsearch sh -c 'curl -fsS -u "elastic:$ELASTIC_PASSWORD" http://127.0.0.1:9200/im-msg/_count' | jq .count; }

# alive <服务>：服务自己能用了
alive() {
  case $1 in
    mysql) compose exec -T mysql sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot -h127.0.0.1 -e "SELECT 1"' ;;
    redis) compose exec -T redis sh -c 'redis-cli -a "$REDIS_PASSWORD" --no-auth-warning ping' | grep PONG ;;
    rabbitmq) curl -fsS -K - <<< "user = \"im:$(value RABBITMQ_PASSWORD)\"
url = http://127.0.0.1:15672/api/overview" ;;
    elasticsearch) compose exec -T elasticsearch sh -c 'curl -fsS -u "elastic:$ELASTIC_PASSWORD" "http://127.0.0.1:9200/_cluster/health?wait_for_status=yellow&timeout=1s"' ;;
  esac > /dev/null 2>&1
}

# outage <服务> <名称> <按接口文档停着时可以不能用的功能，用 / 分开>
outage() {
  local end=$((SECONDS + SLOT)) stopped started up=0
  stopped=$(now)
  compose kill "$1" >&2 # 直接杀掉，比正常停止更狠：没来得及落盘的就丢了
  sleep 30
  started=$(now)
  compose start "$1" >&2
  for _ in $(seq 300); do
    alive "$1" && up=$(now) && break
    sleep 0.2
  done
  ((up > 0)) || { echo "$2 没有起来" >&2; exit 1; }
  sleep "$((end > SECONDS ? end - SECONDS : 0))"
  echo "$2 $3 $stopped $started $up $(now)" >> "$dir/cuts"
}

start_all
# 只用来登录的人，和试新建连接、对账用的两个终端。密码是 bench-login，令牌现场生成，都只在这个临时库里有效
scalar "INSERT INTO users (id, username, display_name, password_hash, source, org_seq, created_at, updated_at) VALUES (9001, 'BENCHLOGIN', '压测登录',
    '\$argon2id\$v=19\$m=8192,t=1,p=1\$yObM7bQPehYFQhrP+VG2Cw\$wB4P6LnlcG5XijjbxFBIV731cLgNxpH9HFyUrh76/OQ', 'manual', 1, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3));
  INSERT INTO user_departments (user_id, dept_id, is_primary, org_seq) VALUES (9001, 1, TRUE, 1)"
extra=()
for user in 1 2; do
  token=at_$(head -c 24 /dev/urandom | base64 | tr '+/' '-_')
  scalar "INSERT INTO devices (id, user_id, platform, created_at, updated_at) VALUES ('dv_extra_$user', $user, 'android', UTC_TIMESTAMP(3), UTC_TIMESTAMP(3));
    INSERT INTO sessions (id, device_id, user_id, refresh_hash, expires_at, access_hash, access_expires_at, created_at)
      VALUES (RANDOM_BYTES(16), 'dv_extra_$user', $user, RANDOM_BYTES(32), UTC_TIMESTAMP(3) + INTERVAL 1 DAY,
        X'$(printf %s "$token" | sha256sum | cut -d' ' -f1)', UTC_TIMESTAMP(3) + INTERVAL 1 DAY, UTC_TIMESTAMP(3))"
  extra+=("{\"device\":\"dv_extra_$user\",\"token\":\"$token\"}")
done
(IFS=,; echo "[${extra[*]}]") > "$dir/extra.json"
chmod 644 "$dir/extra.json"
stored=$(scalar "SELECT COUNT(*) FROM messages")
docs=$(indexed)

echo "### 压测中逐个停掉依赖服务，各停 30 秒"
rm -f "$dir/cuts"
docker run --rm --network host --ulimit nofile=65536:65536 -v "$bench/outage.js:/outage.js:ro" -v "$dir:/data:ro" \
  -e ADDR="$ADDR" -e SECONDS="$((40 + 4 * SLOT + 30))" -e LOGIN=bench-login "$K6_IMAGE" run --quiet --log-format raw /outage.js > "$dir/outage.out" 2> "$dir/outage.log" &
k6_pid=$!
sleep 40
outage mysql MySQL 全部
outage redis Redis 申请下载票据/AI写作/就绪检查
outage rabbitmq RabbitMQ 就绪检查
outage elasticsearch Elasticsearch 全局搜索
wait "$k6_pid" || { tail -c 3000 "$dir/outage.log"; exit 1; }
stored=$(($(scalar "SELECT COUNT(*) FROM messages") - stored))
"$dir/bench" outage-report -stored "$stored" "$dir/outage.log" "$dir/cuts" || failed=1

begin=$(now)
for _ in $(seq 120); do
  left=$(scalar "SELECT (SELECT COUNT(*) FROM outbox) + (SELECT COUNT(*) FROM blobs WHERE thumb_status = 'pending')")
  added=$(($(indexed) - docs))
  [[ $left == 0 && $added == "$stored" ]] && break
  sleep 1
done
dead=$(scalar "SELECT COUNT(*) FROM dead_tasks")
echo "- 压完又过 $((($(now) - begin) / 1000)) 秒：异步任务还剩 $left 个，死信 $dead 个；新消息 $stored 条，进了索引 $added 条"
if [[ $left == 0 && $dead == 0 && $added == "$stored" ]]; then
  echo "- 任务和索引都补齐：达标"
else
  echo "- 任务和索引都补齐：**不达标**"
  failed=1
fi
exit "$failed"
