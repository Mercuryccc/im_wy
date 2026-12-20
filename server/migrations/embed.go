// Package migrations 放数据库迁移文件（golang-migrate 格式），规则见 README.md。
// 迁移文件随程序一起编译进去，由 imserver migrate 执行。
package migrations

import "embed"

// FS 是全部迁移文件。
//
//go:embed *.up.sql
var FS embed.FS
