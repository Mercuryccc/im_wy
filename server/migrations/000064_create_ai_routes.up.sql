-- AI 每项能力用哪个模型（技术设计「数据模型」ai_routes，docs/api/http/ai.md「能力路由」）。没有这一行的能力还没有配置。
-- 模型写成“提供方 ID:模型名”，就是接口里的 model_id。技术设计之外补了 public_scope、updated_at、updated_by。
CREATE TABLE ai_routes (
  feature           VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'chat、summary、writing、kb',
  primary_model     VARCHAR(160) NOT NULL,
  fallback_model    VARCHAR(160) NOT NULL DEFAULT '' COMMENT '没有备选时为空',
  selectable_models JSON         NOT NULL COMMENT '用户可选的模型',
  allow_public      BOOLEAN      NOT NULL,
  public_scope      VARCHAR(8)   CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'all 全员，depts 指定部门（含下级）',
  public_dept_ids   JSON         NOT NULL,
  updated_at        DATETIME(3)  NOT NULL,
  updated_by        BIGINT       NOT NULL,
  PRIMARY KEY (feature)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
