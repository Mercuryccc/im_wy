# Office 转 PDF：官方镜像加上中文字体的对应，字体文件用镜像自带的，不另外下载。
# 固定版本：compose.dev.yml 里有的启动参数是较新的 8.x 才有的，旧镜像不认识会起不来；用不带 Chromium 的一种，只留 Office 转换。
# 生产镜像在离线构建机上构建后随离线包导入，服务器不访问公网。
FROM gotenberg/gotenberg:8.40.0-libreoffice
COPY fonts.conf /etc/fonts/conf.d/35-im-fonts.conf
# 逐个检查：对不上的（例如换了版本，自带的字体改了名）不让构建成功。
RUN sed -n 's|.*<family>\(.*\)</family><prefer><family>\(.*\)</family>.*|\1=\2|p' /etc/fonts/conf.d/35-im-fonts.conf | { n=0; \
      while IFS='=' read -r name want; do \
        got=$(fc-match -f '%{family}' "$name"); n=$((n+1)); \
        case "$got" in "$want"*) ;; *) echo "$name 应换成 $want，实际是 $got" >&2; exit 1 ;; esac; \
      done; [ "$n" -gt 0 ] && echo "$n 个字体名称都对得上"; }
