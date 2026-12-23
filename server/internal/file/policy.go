package file

import (
	"slices"
	"strings"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// DefaultMaxFileSize 是单文件上限的默认值 4 GB。
const DefaultMaxFileSize = 4 << 30

// Policy 是文件策略（files.md「GET /api/v1/files/policy」）。后台的“消息与文件设置”接上前一直用 DefaultPolicy。
type Policy struct {
	MaxFileSize int64
	TypeRule    string   // protocol.FileTypeRuleBlacklist 或 FileTypeRuleWhitelist
	Extensions  []string // 小写、不带点
}

// DefaultPolicy 是默认策略：4 GB、空黑名单（不拦截）。
func DefaultPolicy() Policy {
	return Policy{MaxFileSize: DefaultMaxFileSize, TypeRule: protocol.FileTypeRuleBlacklist, Extensions: []string{}}
}

// Allows 报告策略是否允许这个扩展名：黑名单下没列出的、白名单下列出的才允许；没有扩展名时黑名单允许、白名单拒绝。
func (p Policy) Allows(ext string) bool {
	listed := ext != "" && slices.Contains(p.Extensions, ext)
	if p.TypeRule == protocol.FileTypeRuleWhitelist {
		return listed
	}
	return !listed
}

// mimeTypes 按扩展名定 MIME 类型（服务端定，不接受客户端的值）；表外的一律 application/octet-stream。
// 不用 mime.TypeByExtension：它读系统的类型表，各机器结果不同。
var mimeTypes = map[string]string{
	"jpg": "image/jpeg", "jpeg": "image/jpeg", "png": "image/png", "gif": "image/gif", "webp": "image/webp",
	"bmp": "image/bmp", "svg": "image/svg+xml", "pdf": "application/pdf",
	"txt": "text/plain; charset=utf-8", "log": "text/plain; charset=utf-8", "md": "text/markdown; charset=utf-8",
	"csv": "text/csv; charset=utf-8", "json": "application/json", "xml": "application/xml", "html": "text/html",
	"htm": "text/html",
	"doc": "application/msword", "xls": "application/vnd.ms-excel", "ppt": "application/vnd.ms-powerpoint",
	"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	"wps":  "application/vnd.ms-works", "et": "application/vnd.ms-excel", "dps": "application/vnd.ms-powerpoint",
	"zip": "application/zip", "gz": "application/gzip", "7z": "application/x-7z-compressed", "rar": "application/vnd.rar",
	"tar": "application/x-tar", "mp4": "video/mp4", "mp3": "audio/mpeg",
}

// MimeOf 是文件名对应的 MIME 类型。
func MimeOf(name string) string {
	if m, ok := mimeTypes[Ext(name)]; ok {
		return m
	}
	return "application/octet-stream"
}

// stickerExts 是收藏表情接受的图片（stickers.md）：GIF、PNG、JPG、WebP。
var stickerExts = []string{"jpg", "jpeg", "png", "gif", "webp"}

// 预览方式按扩展名定（files.md「GET /api/v1/files/{file_id}/preview」）。
var (
	officeExts = extSet("doc docx xls xlsx ppt pptx wps et dps")
	textExts   = extSet("txt log md csv json xml yaml yml ini conf sql sh bat ps1 py go java js ts c h cpp cs")
	unsafeExts = extSet("html htm xhtml xht shtml svg svgz mht mhtml")
)

func extSet(list string) map[string]bool {
	m := map[string]bool{}
	for _, e := range strings.Fields(list) {
		m[e] = true
	}
	return m
}

// previewOf 是文件的预览状态。图片和 PDF 直接看原文件，文本看前 1 MB；Office 转换还没接上，
// 是 unsupported（客户端提示下载查看）。
func previewOf(f db.GetFileRow) protocol.FilePreview {
	ext := Ext(f.Name)
	unsupported := func(kind, reason string) protocol.FilePreview {
		return protocol.FilePreview{Kind: kind, Status: protocol.FilePreviewStatusUnsupported, Reason: reason}
	}
	switch {
	case imageExts[ext]:
		return protocol.FilePreview{Kind: protocol.FilePreviewKindImage, Status: protocol.FilePreviewStatusReady,
			ContentType: MimeOf(f.Name)}
	case ext == "pdf":
		return protocol.FilePreview{Kind: protocol.FilePreviewKindPDF, Status: protocol.FilePreviewStatusReady,
			ContentType: "application/pdf"}
	case officeExts[ext]:
		return unsupported(protocol.FilePreviewKindOffice, protocol.FilePreviewReasonTypeUnsupported)
	case textExts[ext]:
		return protocol.FilePreview{Kind: protocol.FilePreviewKindText, Status: protocol.FilePreviewStatusReady,
			ContentType: "text/plain; charset=utf-8", Truncated: f.Size > textMax}
	case unsafeExts[ext]:
		return unsupported(protocol.FilePreviewKindNone, protocol.FilePreviewReasonUnsafeType)
	}
	return unsupported(protocol.FilePreviewKindNone, protocol.FilePreviewReasonTypeUnsupported)
}
