#!/usr/bin/env bash
# 本机开发：连 deploy/compose.dev.yml 起的依赖服务，运行 imserver 的一个子命令（migrate、serve、worker）。
# 由 make dev、make dev-worker 调用，不要用在任何服务器上。
# 迁移后第一次使用，先建内置管理员：bash deploy/dev-run.sh admin create（即 imctl admin create，初始密码只显示一次）。
#
# - 口令取自 deploy/dev.env；放进连接串时不转义，自己改口令时只用字母和数字。
# - 已经设置的 IM_* 环境变量优先，方便连别的数据库或换数据目录。
# - 数据目录默认是 deploy/dev-data（不提交），第一次运行时在里面生成主密钥 keys/kek，已存在就不动；
#   还没有内网证书 keys/ca 时也生成一套（imctl ca init），给证书和降级接口用。
#   自己设了 IM_DATA_DIR 时不代为生成。
set -euo pipefail

deploy=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
env_file=$deploy/dev.env
data=$deploy/dev-data

die() { echo "$*" >&2; exit 1; }

[[ -f $env_file ]] || die "没有 deploy/dev.env，请先运行 make dev（会生成它并起依赖服务）"

# password <名称>：从 dev.env 取一项，没有或留空时报错，不打印内容。
password() {
  local v
  v=$(sed -n "s/^$1=//p" "$env_file")
  [[ -n $v ]] || die "deploy/dev.env 里没有填 $1"
  printf '%s' "$v"
}

# 口令先取到变量里：写在 export 的参数里时，取不到也不会中止。
mysql_password=$(password MYSQL_PASSWORD)
redis_password=$(password REDIS_PASSWORD)
rabbitmq_password=$(password RABBITMQ_PASSWORD)
elastic_password=$(password ELASTIC_PASSWORD)
if [[ -z ${IM_MYSQL_DSN:-} ]]; then
  export IM_MYSQL_DSN="im:$mysql_password@tcp(127.0.0.1:3306)/im"
  # 和服务器上一样：用管理账号迁移，迁移后 im 账号只能读写数据，操作日志只能查和写
  if [[ ${1:-} == migrate ]]; then
    mysql_root_password=$(password MYSQL_ROOT_PASSWORD)
    export IM_MYSQL_ADMIN_DSN="root:$mysql_root_password@tcp(127.0.0.1:3306)/im"
  fi
fi
if [[ -z ${IM_REDIS_ADDR:-} ]]; then
  export IM_REDIS_ADDR=127.0.0.1:6379 IM_REDIS_PASSWORD="$redis_password"
fi
export IM_RABBITMQ_URL="${IM_RABBITMQ_URL:-amqp://im:$rabbitmq_password@127.0.0.1:5672/}"
if [[ -z ${IM_ES_URL:-} ]]; then
  export IM_ES_URL=http://127.0.0.1:9200 IM_ES_PASSWORD="$elastic_password"
fi
export IM_GOTENBERG_URL="${IM_GOTENBERG_URL:-http://127.0.0.1:3000}"

if [[ -z ${IM_DATA_DIR:-} ]]; then
  export IM_DATA_DIR=$data
  kek=$data/keys/kek
  if [[ ! -e $kek ]]; then
    # 换了主密钥，已有的文件就再也打不开了，所以有旧文件时不生成新的。
    if [[ -n $(ls -A "$data/blobs" 2>/dev/null) ]]; then
      die "deploy/dev-data 里有加密文件，但主密钥 keys/kek 不见了：请找回它，或删掉整个 deploy/dev-data 重新开始"
    fi
    umask 077
    mkdir -p "$data/keys"
    # 先写临时文件再改名：中途打断不会留下半个密钥，两个终端同时第一次运行也只留下一个。
    tmp=$(mktemp "$data/keys/.kek.XXXXXX")
    head -c 32 /dev/urandom | base64 > "$tmp"
    mv -n "$tmp" "$kek"
    rm -f "$tmp"
    echo "已生成本机开发用的主密钥 deploy/dev-data/keys/kek（不提交，不要用在任何服务器上）"
  fi
  if [[ ! -e $data/keys/ca ]]; then
    (cd "$deploy/../server" && go run ./cmd/imctl ca init --host localhost --host 127.0.0.1 --data-dir "$data") ||
      [[ -e $data/keys/ca ]] # 两个终端同时第一次运行时，另一个先生成好了
  fi
fi

cd "$deploy/../server"
if [[ ${1:-} == admin ]]; then
  exec go run ./cmd/imctl "$@"
fi
exec go run ./cmd/imserver "$@"
