# Elasticsearch + IK 中文分词插件。插件版本必须与 Elasticsearch 完全一致，锁定的版本见 deploy/dev.env.example 的 ES_VERSION；
# 起来后用 check.sh 检查版本和分词。
# 生产镜像在离线构建机上构建后随离线包导入，服务器不访问公网。
ARG ES_VERSION
FROM docker.elastic.co/elasticsearch/elasticsearch:${ES_VERSION}
ARG ES_VERSION
RUN bin/elasticsearch-plugin install --batch "https://get.infini.cloud/elasticsearch/analysis-ik/${ES_VERSION}"

# 扩展词典（部门名和人员姓名）的地址，由 im-server 在容器内网提供（IM_DICT_ADDR），如 http://im-server:8081/ik/words.txt。
# IK 每分钟看一次，变了就重新取，不用重启。不填时只用自带词典；取不到时也照常启动，只是没有这些词。
ARG IK_DICT_URL=
RUN if [ -n "$IK_DICT_URL" ]; then \
      cfg=config/analysis-ik/IKAnalyzer.cfg.xml; \
      sed -i "s#</properties>#<entry key=\"remote_ext_dict\">$IK_DICT_URL</entry></properties>#" "$cfg" && grep -q remote_ext_dict\"\>http "$cfg"; \
    fi
