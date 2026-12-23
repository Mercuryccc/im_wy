package client

import "im/server/internal/protocol"

// ValidVersion 判断是不是三段数字的版本号，例如 1.0.4。
func ValidVersion(v string) bool { return validVersion(v) }

// Outdated 报告 version 低于该终端类型现在发布的版本（管理后台终端列表的“旧版本”）。没有发布清单、清单里没有这一端、
// 或 version 不是合法的版本号（例如还没建过连）时为 false。
func (r *Release) Outdated(platform, version string) bool {
	if r == nil || !validVersion(version) {
		return false
	}
	rel, ok := r.releases[platform]
	return ok && compareVersions(version, rel.version) < 0
}

// UpgradeRequired 检查 WebSocket auth 上报的客户端版本（docs/api/http/client.md「最低版本」）：低于该终端类型的
// 最低版本时返回 client_upgrade_required 的错误内容，否则返回 nil。没有发布清单、或清单里没有这一端时不限制。
// version 须是合法的版本号（ValidVersion）；base 是本服务器地址（scheme://host），用来拼安装包的下载地址。
func (r *Release) UpgradeRequired(platform, version, base string) *protocol.Error {
	if r == nil {
		return nil
	}
	rel, ok := r.releases[platform]
	if !ok || rel.minVersion == "" || compareVersions(version, rel.minVersion) >= 0 {
		return nil
	}
	d := map[string]any{"min_version": rel.minVersion, "latest_version": rel.version}
	if rel.pkg != nil { // 浏览器端没有安装包，刷新页面即可
		d["download_url"] = downloadURL(base, rel.pkg.m.FileName)
	}
	return &protocol.Error{Code: protocol.CodeClientUpgradeRequired,
		Msg: "当前版本过低，请升级到 " + rel.version + " 后使用", Details: d}
}
