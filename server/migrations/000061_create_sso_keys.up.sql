-- id_token 和退出令牌的签名密钥（技术设计「统一认证」，docs/api/sso.md「签名密钥」）。私钥用主密钥加密。
-- 第一把在服务第一次启动时生成；轮换后旧的留 24 小时供验签，之后删除。
CREATE TABLE sso_keys (
  kid         VARCHAR(32)     CHARACTER SET ascii COLLATE ascii_bin NOT NULL COMMENT 'k-创建日期-序号，如 k-20270111-01',
  private_enc VARBINARY(4096) NOT NULL COMMENT 'PKCS#8 格式的 RSA 私钥，加密',
  created_at  DATETIME(3)     NOT NULL,
  expires_at  DATETIME(3)     NULL COMMENT '旧密钥从 JWKS 删除的时间；正在用的为空',
  PRIMARY KEY (kid)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_0900_ai_ci;
