#!/usr/bin/env bash
# 压测中逐个停掉 MySQL、Redis、RabbitMQ、Elasticsearch：各直接杀掉、停 30 秒再起来，1000 个终端照常聊天（outage.js），
# 看哪些功能受影响、多久恢复、消息丢没丢。应当怎样见 README.md。
# 用法：bash tools/bench/outage.sh <数据目录>，约 15 分钟。前提和 server.sh 一样，也会清空开发环境的数据。
set -euo pipefail
[[ $# == 1 ]] || { echo "用法：outage.sh <数据目录>" >&2; exit 1; }
# shellcheck source=mixed.sh
source "$(dirname "${BASH_SOURCE[0]}")/mixed.sh" "$1" 600 100000
SLOT=150 # 每个服务占多少秒：停 30 秒，其余留给启动和恢复，能用以后至少要看 30 秒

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

# outage <服务> <名称> <按接口文档停着时应当不能用的“功能=错误”，用 / 分开；写“全部”时其余的也可以不能用>
# 错误可以用 | 接着写几个：第一个必须出现过，后面的发出启动命令以后才可以有
outage() {
  local end=$((SECONDS + SLOT)) stopped started up=0
  [[ -z $down ]] || return 0
  stopped=$(now)
  compose kill "$1" >&2 # 直接杀掉进程：还在它内存里的会丢，已经写给操作系统的不会
  sleep 30
  started=$(now)
  compose start "$1" >&2
  while ((SECONDS < end)); do
    alive "$1" && up=$(now) && break
    sleep 0.2
  done
  if ((up == 0)); then # 后面的不再停，等 k6 结束照常汇总
    down=$2
    compose logs --tail 50 "$1" >&2
  fi
  sleep "$((end > SECONDS ? end - SECONDS : 0))"
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$2" "$3" "$stopped" "$started" "$up" "$(now)" >> "$dir/cuts"
}

# excerpt：每一段里、第一次停之前、最后一段之后，im-server、im-worker 记的警告和错误，级别、说明、地址都一样的只打印前 3 条。
# 日志里没有令牌、密码和消息正文
excerpt() {
  local name from to log
  {
    printf '第一次停之前\t%s\t%s\n' "$began" "$(head -n 1 "$dir/cuts" | cut -f 3)"
    awk -F '\t' '{ printf "停 %s 时\t%s\t%s\n", $1, $3, $6 }' "$dir/cuts"
    printf '最后一段之后\t%s\t%s\n' "$(tail -n 1 "$dir/cuts" | cut -f 6)" "$(now)"
  } | while IFS=$'\t' read -r name from to; do
    for log in serve worker; do
      echo "== $name，$log.log 里的警告和错误"
      awk -v from="$(clock "$from")" -v to="$(clock "$to")" '
        function field(name) { return match($0, "\"" name "\":\"[^\"]*") ? substr($0, RSTART, RLENGTH) : "" }
        /"level":"(WARN|ERROR)"/ {
          at = substr(field("time"), 9, 19)
          if (at < from || at > to) next
          where = field("path") field("t")
          gsub(/\/[^\/]*[0-9][^\/]*/, "/*", where) # 地址里的编号各不相同
          n++
          key = field("level") field("msg") where
          if (!(key in seen)) kinds++
          if (seen[key]++ < 3) print substr($0, 1, 600)
        }
        END { printf "共 %d 条，%d 种，每种最多打印 3 条\n", n, kinds }' "$dir/$log.log"
    done
  done
}
clock() { date -d "@$(($1 / 1000))" +%FT%T; } # 和服务写日志用的一样，是本机的时区

start_all
# 只用来登录的人，和试新建连接、对账、写作辅助用的三个终端。密码是 bench-login，令牌现场生成，都只在这个临时库里有效
scalar "INSERT INTO users (id, username, display_name, password_hash, source, org_seq, created_at, updated_at) VALUES (9001, 'BENCHLOGIN', '压测登录',
    '\$argon2id\$v=19\$m=8192,t=1,p=1\$yObM7bQPehYFQhrP+VG2Cw\$wB4P6LnlcG5XijjbxFBIV731cLgNxpH9HFyUrh76/OQ', 'manual', 1, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3));
  INSERT INTO user_departments (user_id, dept_id, is_primary, org_seq) VALUES (9001, 1, TRUE, 1)"
extra=()
for user in 1 2 3; do
  token=at_$(head -c 24 /dev/urandom | base64 | tr '+/' '-_')
  scalar "INSERT INTO devices (id, user_id, platform, created_at, updated_at) VALUES ('dv_extra_$user', $user, 'android', UTC_TIMESTAMP(3), UTC_TIMESTAMP(3));
    INSERT INTO sessions (id, device_id, user_id, refresh_hash, expires_at, access_hash, access_expires_at, created_at)
      VALUES (RANDOM_BYTES(16), 'dv_extra_$user', $user, RANDOM_BYTES(32), UTC_TIMESTAMP(3) + INTERVAL 1 DAY,
        X'$(printf %s "$token" | sha256sum | cut -d' ' -f1)', UTC_TIMESTAMP(3) + INTERVAL 1 DAY, UTC_TIMESTAMP(3))"
  extra+=("{\"device\":\"dv_extra_$user\",\"token\":\"$token\"}")
done
(IFS=,; echo "[${extra[*]}]") > "$dir/extra.json"
chmod 644 "$dir/extra.json"
docs=$(indexed)

echo "### 压测中逐个停掉依赖服务，各停 30 秒"
echo
echo "- 机器：$(sed -n '/^model name/{s/.*: //p;q}' /proc/cpuinfo)" # CI 每次分到的快慢能差一倍
: > "$dir/cuts"
down= # 没起来的那个服务
began=$(now)
docker run --rm --network host --ulimit nofile=65536:65536 -v "$bench/outage.js:/outage.js:ro" -v "$dir:/data:ro" \
  -e ADDR="$ADDR" -e SECONDS="$((40 + 4 * SLOT + 30))" -e TOP="$messages" -e LOGIN=bench-login "$K6_IMAGE" run --quiet --log-format raw /outage.js > "$dir/outage.out" 2> "$dir/outage.log" &
k6_pid=$!
sleep 40
outage mysql MySQL "全部/发消息=internal/就绪检查=HTTP 503"
outage redis Redis "申请下载票据=HTTP 500/AI查结果=HTTP 500|HTTP 404/就绪检查=HTTP 503"
outage rabbitmq RabbitMQ "就绪检查=HTTP 503"
# 启动那几秒，查不完返回 422
outage elasticsearch Elasticsearch "全局搜索=HTTP 503|HTTP 422/会话内搜索=降级，退回 MySQL|HTTP 422"
wait "$k6_pid" || {
  failed=1
  echo "- **k6 中途退出**"
  { grep -v '^{' "$dir/outage.log" || echo "k6 没有留下别的输出"; } | tail -c 3000 >&2
}
[[ $down != MySQL ]] || { echo "- **MySQL 没有起来**，后面的核对不了"; exit 1; }
scalar "SELECT BIN_TO_UUID(id) FROM messages WHERE seq > $messages" > "$dir/stored"
"$dir/bench" outage-report -terminals "$(jq length "$dir/devices.json")" "$dir/outage.log" "$dir/cuts" "$dir/stored" || { failed=1; excerpt >&2; }

drain 400 # 失败的任务隔 10 秒、1 分钟、5 分钟重试，停得久的可能要等到第三次
stored=$(wc -l < "$dir/stored")
for _ in $(seq 30); do
  added=$(($(indexed || echo 0) - docs))
  [[ $added == "$stored" ]] && break
  sleep 1
done
echo "- 压完又过 $took 秒：异步任务还剩 $left 个，处理失败和死信 $broken 个；新消息 $stored 条，进了索引 $added 条"
if [[ $left == 0 && $broken == 0 && $added == "$stored" ]]; then
  echo "- 任务和索引都补齐：达标"
else
  echo "- 任务和索引都补齐：**不达标**"
  failed=1
fi
exit "$failed"
