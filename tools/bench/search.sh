#!/usr/bin/env bash
# 在单独的 Elasticsearch 容器里造数、建索引并压测搜索，结果打印到标准输出。
# 用法：bash tools/bench/search.sh <消息条数> <文件份数> [堆，默认 4g] [n 元子字段的最小长度，默认 1]
# 例：  bash tools/bench/search.sh 40000000 100000 8g
#
# 中断后原样再运行一次，从断点接着造。需要 Linux、Docker；没有 Go 时先在别的机器上编译好放到 tools/bench/bench：
#   CGO_ENABLED=0 GOOS=linux go build -o bench .
# 服务器连不了公网时，先导入镜像 im-elasticsearch:<版本>（docker save、docker load），脚本就不再构建。
# 容器只监听本机，数据全部虚构，所以没有开安全认证。用完删除：docker rm -f im-bench-es; docker volume rm im-bench-es
set -euo pipefail

messages=${1:?用法见文件开头} files=${2:?用法见文件开头} heap=${3:-4g} gram=${4:-1}
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
version=$(sed -n 's/^ES_VERSION=//p' "$root/deploy/dev.env.example")
image=im-elasticsearch:$version
name=im-bench-es
export IM_BENCH_ES_URL=http://127.0.0.1:9201

cd "$root/tools/bench"
if [[ -x bench && -z $(command -v go) ]]; then bench=./bench; else
  bench=$(mktemp -d)/bench
  go build -o "$bench" .
fi
docker image inspect "$image" > /dev/null 2>&1 || docker build -q --build-arg "ES_VERSION=$version" -t "$image" "$root/deploy/elasticsearch" >&2
docker rm -f "$name" > /dev/null 2>&1 || true # 数据在卷里，删容器不影响续造
docker run -d --name "$name" -p 127.0.0.1:9201:9200 -v "$name:/usr/share/elasticsearch/data" --ulimit nofile=65536:65536 \
  -e discovery.type=single-node -e xpack.security.enabled=false -e "ES_JAVA_OPTS=-Xms$heap -Xmx$heap" "$image" > /dev/null
for _ in $(seq 120); do
  curl -fsS "$IM_BENCH_ES_URL/_cluster/health?wait_for_status=yellow&timeout=5s" > /dev/null 2>&1 && break
  sleep 2
done
curl -fsS "$IM_BENCH_ES_URL/_cluster/health" > /dev/null || { docker logs --tail 50 "$name" >&2; exit 1; }

echo "## 搜索：$messages 条消息、$files 份文件"
echo
echo "机器：$(sed -n '/^model name/{s/.*: //p;q}' /proc/cpuinfo)，$(nproc) 核，内存 $(free -g | awk '/^Mem:/ { print $2 }') GB，数据盘剩余 $(df -h --output=avail "$(docker info -f '{{.DockerRootDir}}')" | tail -1 | tr -d ' ')；Elasticsearch $version，堆 $heap"
echo
"$bench" load -messages "$messages" -files "$files" -min-gram "$gram" >&2
"$bench" report
echo
status=0
"$bench" search || status=$? # 不达标时也接着打印内存，再以失败退出
echo
echo "查询结束时内存：$(free -m | awk '/^Mem:/ { printf "已用 %d MB，文件缓存 %d MB", $3, $6 }')；索引共 $(docker exec "$name" du -sh /usr/share/elasticsearch/data | cut -f1)"
exit "$status"
