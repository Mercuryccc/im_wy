// Package version 保存构建时注入的版本号。
//
// 发版时用 -ldflags "-X im/server/internal/version.Version=1.0.0" 写入。
package version

// Version 是服务端和 imctl 的语义化版本号；本地开发构建为 "dev"。
var Version = "dev"
