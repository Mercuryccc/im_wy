package protocol

import "time"

// 客户端版本检查、自动更新清单和下载页数据，含义和示例见 docs/api/http/client.md。

// CodeClientUpgradeRequired 是客户端版本低于服务端要求的最低版本。
// 只在 WebSocket 的 auth 响应里返回（见 docs/api/ws.md），没有 HTTP 状态；details 见 ClientUpgradeRequiredDetails。
const CodeClientUpgradeRequired = "client_upgrade_required"

// ClientUpgradeRequiredDetails 是 client_upgrade_required 的 details。
type ClientUpgradeRequiredDetails struct {
	// MinVersion 是本终端类型要求的最低版本。
	MinVersion string `json:"min_version"`
	// LatestVersion 是服务端发布的最新版本；浏览器端为当前页面应载入的版本。
	LatestVersion string `json:"latest_version"`
	// DownloadURL 是新版本安装包的下载地址；浏览器端为空，刷新页面即可。
	DownloadURL string `json:"download_url,omitempty"`
}

// ClientTauriUpdate 是桌面端 Tauri 更新器的检查结果：有新版本时 200 返回本结构，没有时返回 204 无响应体。
// 字段名和格式由 Tauri 2 的 updater 插件规定，不能改。
type ClientTauriUpdate struct {
	// Version 是新版本号，语义化版本，例如 1.0.4。
	Version string `json:"version"`
	// PubDate 是发布时间。
	PubDate time.Time `json:"pub_date"`
	// URL 是安装包的下载地址（本服务器上的 MSI）。
	URL string `json:"url"`
	// Signature 是安装包签名文件（.sig）的全部内容，由开发团队的私钥签名，客户端用内置公钥校验。
	Signature string `json:"signature"`
	// Notes 是更新说明。
	Notes string `json:"notes,omitempty"`
}

// ClientLatestQuery 是 GET /api/v1/client/latest 的查询参数。
type ClientLatestQuery struct {
	// Platform 是终端类型：windows、web、android、harmony。
	Platform string `json:"platform" form:"platform"`
	// Version 是本机当前版本，可空；传了才计算 update_available 和 upgrade_required。
	Version string `json:"version,omitempty" form:"version"`
}

// ClientPackage 是一个安装包。
type ClientPackage struct {
	// Platform 是终端类型：windows、android、harmony。
	Platform string `json:"platform"`
	// Name 是显示名称，例如“Windows 客户端”“安卓 App”。
	Name string `json:"name"`
	// Version 是版本号。
	Version string `json:"version"`
	// FileName 是文件名，例如 im-desktop_1.0.4_x64.msi。
	FileName string `json:"file_name"`
	// Size 是字节数。
	Size int64 `json:"size"`
	// SHA256 是文件的 SHA-256，十六进制小写，供下载后校验。
	SHA256 string `json:"sha256"`
	// URL 是下载地址。
	URL string `json:"url"`
	// PubDate 是发布时间。
	PubDate time.Time `json:"pub_date"`
	// Notes 是更新说明。
	Notes string `json:"notes,omitempty"`
	// MinOS 是支持的系统，显示用，例如“Windows 10 / 11”。
	MinOS string `json:"min_os,omitempty"`
}

// ClientLatestResponse 是 GET /api/v1/client/latest 的响应。
type ClientLatestResponse struct {
	// Platform 是查询的终端类型。
	Platform string `json:"platform"`
	// LatestVersion 是服务端发布的最新版本。
	LatestVersion string `json:"latest_version"`
	// MinVersion 是最低可用版本，低于它的客户端建连时被要求升级。
	MinVersion string `json:"min_version"`
	// UpdateAvailable 为 true 表示请求里的 version 低于最新版本。
	UpdateAvailable bool `json:"update_available"`
	// UpgradeRequired 为 true 表示请求里的 version 低于最低版本。
	UpgradeRequired bool `json:"upgrade_required"`
	// Package 是最新版本的安装包；浏览器端、或该端还没有发布安装包时为 null。
	Package *ClientPackage `json:"package"`
}

// ClientRootCA 是下载页上的内网根证书信息。
type ClientRootCA struct {
	// CertURL 是根证书文件的下载地址（80 端口，HTTP），地址和格式见 docs/api/offline.md。
	CertURL string `json:"cert_url"`
	// GuideURL 是导入说明页的地址（80 端口，HTTP）。
	GuideURL string `json:"guide_url"`
	// SHA256Fingerprint 是根证书的 SHA-256 指纹，冒号分隔的十六进制大写，供导入前核对。
	SHA256Fingerprint string `json:"sha256_fingerprint"`
	// Subject 是证书主题，例如 CN=某单位 IM 内网根证书。
	Subject string `json:"subject"`
	// NotAfter 是到期时间。
	NotAfter time.Time `json:"not_after"`
}

// ClientDocLink 是下载页上的一个文档入口，例如开放接口接入指南。
type ClientDocLink struct {
	// Title 是标题。
	Title string `json:"title"`
	// Desc 是一句话说明，可空。
	Desc string `json:"desc,omitempty"`
	// URL 是地址（本服务器上的路径）。
	URL string `json:"url"`
}

// ClientDownloadsResponse 是 GET /api/v1/client/downloads 的响应：下载页需要的全部数据。
type ClientDownloadsResponse struct {
	// Packages 是各端最新的安装包，按 windows、android、harmony 排列；还没发布的端不出现。
	Packages []ClientPackage `json:"packages"`
	// RootCA 是内网根证书。
	RootCA ClientRootCA `json:"root_ca"`
	// Docs 是接入文档等入口。
	Docs []ClientDocLink `json:"docs"`
}
