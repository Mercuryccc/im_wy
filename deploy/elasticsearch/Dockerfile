# Elasticsearch + IK 中文分词插件。插件版本必须与 Elasticsearch 完全一致，版本在「工程与技术验证 · 验证：搜索、异步任务与并发」锁定。
# 生产镜像在离线构建机上构建后随离线包导入，服务器不访问公网。
ARG ES_VERSION
FROM docker.elastic.co/elasticsearch/elasticsearch:${ES_VERSION}
ARG ES_VERSION
RUN bin/elasticsearch-plugin install --batch "https://get.infini.cloud/elasticsearch/analysis-ik/${ES_VERSION}"
