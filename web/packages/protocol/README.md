# @im/protocol

前后端协议的 TypeScript 类型，由 `make gen` 根据 `server/internal/protocol` 的 Go 结构体生成到 `src/generated.ts`，请勿手改。

- 前端只依赖这里的类型，不手写接口类型。
- 字段含义、错误码和示例见 `docs/api/`。
- 包的工程配置（package.json、导出入口）在「前端工程骨架与设计令牌」建 pnpm 工作区时补上。
