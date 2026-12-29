package protocol

import (
	"encoding/json"
	"time"
)

// 降级模式的服务端接口：/api/v1/ca、event.push 的 ca_crl 和 ca_renew、p2p.peers、sync.offline，
// 以及直连收发和补传共用的签名格式。含义、校验步骤和示例见 docs/api/offline.md。
// 发现报文、直连帧和 p2p.ack 不是服务端接口，见 docs/design/降级状态机.md。

// event.push 的 kind（降级模式）。
const (
	EventCACRL   = "ca_crl"   // 吊销列表更新，d 为 CACRLEvent
	EventCARenew = "ca_renew" // 要求本终端立即续期设备证书，d 为 CARenewEvent
)

// 证书吊销原因（CARevokedCert.Reason）。
const (
	CARevokeAccountDisabled = "account_disabled" // 账号被禁用
	CARevokeDeviceRemoved   = "device_removed"   // 管理员移除了终端
	CARevokeDeviceWiped     = "device_wiped"     // 远程擦除
	CARevokeLoggedOut       = "logged_out"       // 退出登录
	CARevokeKicked          = "kicked"           // 被强制下线、被挤下线或改密后下线
)

// 要求续期的原因（CARenewEvent.Reason）。
const (
	CARenewExpiring  = "expiring"   // 证书 24 小时内到期而终端还没续期
	CARenewCARotated = "ca_rotated" // 设备 CA 已更换，还要重新取 GET /api/v1/ca/certs
)

// 降级模式的错误码，HTTP 状态见 docs/api/offline.md。
const (
	CodeCAInvalidCSR    = "invalid_csr"     // 400 证书请求无法解析、不是 P-256 或自签名无效
	CodeCAP2PNotAllowed = "p2p_not_allowed" // 403 本终端类型不参与降级模式
)

// CACertsResponse 是 GET /api/v1/ca/certs 的响应：根 CA 和设备 CA 证书，不需要登录。
type CACertsResponse struct {
	// RootPEM 是根 CA 证书，PEM。
	RootPEM string `json:"root_pem"`
	// RootSHA256 是根证书 DER 的 SHA-256 指纹，小写十六进制，供人工核对。
	RootSHA256 string `json:"root_sha256"`
	// DeviceCAPEM 是设备 CA 证书，PEM；直连校验证书链要用。
	DeviceCAPEM string `json:"device_ca_pem"`
	// DeviceCANotAfter 是设备 CA 的到期时间。
	DeviceCANotAfter time.Time `json:"device_ca_not_after"`
}

// CADeviceCertRequest 是 POST /api/v1/ca/device-cert 的请求：申请或续期本终端的设备证书。
type CADeviceCertRequest struct {
	// CSR 是 PKCS#10 证书请求，PEM；公钥必须是 ECDSA P-256。
	// 证书里的 user_id、device_id 取自访问令牌，CSR 的 Subject 和扩展被忽略。
	CSR string `json:"csr"`
}

// CADeviceCertResponse 是 POST /api/v1/ca/device-cert 的响应。
type CADeviceCertResponse struct {
	// Cert 是设备证书，PEM；有效期 7 天，SAN 里有 urn:im:user:<user_id> 和 urn:im:device:<device_id>。
	Cert string `json:"cert"`
	// Chain 是证书链（设备 CA），PEM；直连握手时与设备证书一起出示。
	Chain []string `json:"chain"`
	// Serial 是证书序列号，小写十六进制，不带冒号。
	Serial string `json:"serial"`
	// NotBefore 是生效时间，比签发时间早 5 分钟。
	NotBefore time.Time `json:"not_before"`
	// NotAfter 是到期时间。
	NotAfter time.Time `json:"not_after"`
	// RenewAfter 是建议的下次续期时间：签发后 24 小时。
	RenewAfter time.Time `json:"renew_after"`
}

// CARevokedCert 是吊销列表里的一张证书。
type CARevokedCert struct {
	// Serial 是证书序列号。
	Serial string `json:"serial"`
	// UserID 是证书所属用户。
	UserID int64 `json:"user_id"`
	// DeviceID 是证书所属设备。
	DeviceID string `json:"device_id"`
	// RevokedAt 是吊销时间。
	RevokedAt time.Time `json:"revoked_at"`
	// Reason 是吊销原因，见 CARevoke… 常量。
	Reason string `json:"reason"`
}

// CACRLResponse 是 GET /api/v1/ca/crl 的响应：当前的吊销列表（全量）。
// 只含还没过期（含 3 天宽限）的证书。
type CACRLResponse struct {
	// CRLNumber 是列表版本号，每次变化加 1；终端保存版本号最大的一份。
	CRLNumber int64 `json:"crl_number"`
	// UpdatedAt 是最近一次变化的时间。
	UpdatedAt time.Time `json:"updated_at"`
	// Revoked 是被吊销的证书。
	Revoked []CARevokedCert `json:"revoked"`
}

// CACRLEvent 是 event.push 的 ca_crl：吊销列表更新，内容为全量，字段同 CACRLResponse。
// 认证成功后推一次，之后列表每次变化都推给全部在线的参与降级的终端。
type CACRLEvent struct {
	// Kind 固定为 "ca_crl"。
	Kind string `json:"kind"`
	// CRLNumber 是列表版本号。
	CRLNumber int64 `json:"crl_number"`
	// UpdatedAt 是最近一次变化的时间。
	UpdatedAt time.Time `json:"updated_at"`
	// Revoked 是被吊销的证书。
	Revoked []CARevokedCert `json:"revoked"`
}

// CARenewEvent 是 event.push 的 ca_renew：要求本终端立即续期设备证书。
type CARenewEvent struct {
	// Kind 固定为 "ca_renew"。
	Kind string `json:"kind"`
	// Reason 是原因：expiring 或 ca_rotated。
	Reason string `json:"reason"`
}

// P2PPeersPush 是 p2p.peers 推送帧的 d：降级用的地址表。
// 认证成功后推全量（可分多帧），之后有变化时推增量。
type P2PPeersPush struct {
	// Full 为 true 表示全量，收齐 Parts 帧后整体替换本地地址表；false 表示增量。
	Full bool `json:"full"`
	// Part 是全量分帧时的第几帧，从 1 开始；增量时不出现。
	Part int `json:"part,omitempty"`
	// Parts 是全量的总帧数；每帧最多 500 个终端。
	Parts int `json:"parts,omitempty"`
	// Peers 是全量时本帧的终端，增量时新增或有变化的终端（按 user_id + device_id 覆盖）。
	Peers []P2PPeer `json:"peers"`
	// Removed 是增量时要删除的终端。
	Removed []P2PPeerRef `json:"removed,omitempty"`
	// GeneratedAt 是生成时间。
	GeneratedAt time.Time `json:"generated_at"`
}

// P2PPeer 是地址表里的一个终端。地址只是候选，身份以直连握手时的证书为准。
type P2PPeer struct {
	// UserID 是用户 ID。
	UserID int64 `json:"user_id"`
	// DeviceID 是设备 ID。
	DeviceID string `json:"device_id"`
	// Platform 是终端类型：windows、android、harmony。
	Platform string `json:"platform"`
	// LANAddrs 是最近一次上报的局域网 IPv4 地址。
	LANAddrs []string `json:"lan_addrs"`
	// P2PPort 是直连端口，默认 47100。
	P2PPort int `json:"p2p_port"`
	// CertSerial 是当前设备证书的序列号。
	CertSerial string `json:"cert_serial"`
	// CertNotAfter 是当前设备证书的到期时间。
	CertNotAfter time.Time `json:"cert_not_after"`
	// LastSeenAt 是最近一次在线的时间。
	LastSeenAt time.Time `json:"last_seen_at"`
}

// P2PPeerRef 标识地址表里的一个终端。
type P2PPeerRef struct {
	// UserID 是用户 ID。
	UserID int64 `json:"user_id"`
	// DeviceID 是设备 ID。
	DeviceID string `json:"device_id"`
}

// OfflineSignedVersion 是签名对象当前的格式版本（OfflineSignedMessage.V）。
const OfflineSignedVersion = 1

// OfflineEnvelope 是一条带签名的降级消息：直连收发和补传都用它，接收方原样保存。
// Raw 解码后是 OfflineSignedMessage 的 JSON；签名为 ECDSA P-256 + SHA-256，ASN.1 DER 编码，覆盖 Raw 解码后的全部字节。
type OfflineEnvelope struct {
	// Raw 是原始字节串（UTF-8 JSON），标准 Base64；收到后不要重新序列化。
	Raw string `json:"raw"`
	// Sig 是发送端设备私钥的签名，标准 Base64。
	Sig string `json:"sig"`
}

// OfflineSignedMessage 是签名对象，即 OfflineEnvelope.Raw 解码后的内容。
type OfflineSignedMessage struct {
	// V 是格式版本，当前为 1。
	V int `json:"v"`
	// ID 是消息 ID（UUIDv7）。
	ID string `json:"id"`
	// ConvID 是会话 ID，只能是本地已有的单聊、群聊或文件传输助手（self）会话；降级期间不能新建会话。
	ConvID int64 `json:"conv_id"`
	// SenderID 是发送者的用户 ID。
	SenderID int64 `json:"sender_id"`
	// DeviceID 是发送端的设备 ID。
	DeviceID string `json:"device_id"`
	// CertSerial 是签名所用设备证书的序列号。
	CertSerial string `json:"cert_serial"`
	// Kind 是消息类型：text、image、file。
	Kind string `json:"kind"`
	// Content 是消息内容：text 同 TextContent；image、file 见 OfflineImageContent、OfflineFileContent。
	Content json.RawMessage `json:"content" tstype:"unknown"`
	// HLC 是发送端的混合逻辑时钟，十进制字符串。
	HLC string `json:"hlc"`
}

// OfflineFileDesc 是降级消息里的文件描述：降级期间还没有服务端文件 ID，用内容哈希标识文件。
type OfflineFileDesc struct {
	// Name 是文件名。
	Name string `json:"name"`
	// Size 是字节数。
	Size int64 `json:"size"`
	// Mime 是 MIME 类型。
	Mime string `json:"mime"`
	// SHA256 是整个文件的 SHA-256，小写十六进制；恢复后上传和绑定文件靠它。
	SHA256 string `json:"sha256"`
}

// OfflineImageContent 是降级期间 image 消息的内容。
type OfflineImageContent struct {
	// File 是图片的文件描述。
	File OfflineFileDesc `json:"file"`
	// Width、Height 是原图像素尺寸。
	Width  int `json:"width"`
	Height int `json:"height"`
	// Quote 是引用回复，只填 msg_id 和 sender_id。
	Quote *MsgQuote `json:"quote,omitempty"`
}

// OfflineFileContent 是降级期间 file 消息的内容。
type OfflineFileContent struct {
	// File 是文件描述。
	File OfflineFileDesc `json:"file"`
	// Quote 是引用回复，只填 msg_id 和 sender_id。
	Quote *MsgQuote `json:"quote,omitempty"`
}

// OfflineSyncRequest 是 sync.offline 请求帧的 d：补传一批降级消息。
type OfflineSyncRequest struct {
	// Items 是 1–100 条降级消息，按 hlc 从小到大排序；整帧不超过单帧上限（1 MB）。
	Items []OfflineSyncItem `json:"items"`
}

// OfflineSyncItem 是补传的一条降级消息。
type OfflineSyncItem struct {
	// Raw 是原始字节串，标准 Base64，与直连时收到或发出的完全相同。
	Raw string `json:"raw"`
	// Sig 是签名，标准 Base64。
	Sig string `json:"sig"`
	// FileID 是 image、file 消息的文件在恢复后上传得到的文件 ID；没能上传时为 0。
	FileID int64 `json:"file_id,omitempty"`
}

// 补传结果（OfflineSyncResult.Result）。
const (
	OfflineResultCreated  = "created"  // 新入库
	OfflineResultExists   = "exists"   // 已存在（按消息 ID 去重）
	OfflineResultRejected = "rejected" // 被拒绝，原因见 Reason
)

// 补传被拒绝的原因（OfflineSyncResult.Reason）。
const (
	OfflineRejectBadFormat          = "bad_format"           // 无法解码或解析、版本不对、缺字段或类型不允许
	OfflineRejectCertUnknown        = "cert_unknown"         // 证书不存在，或不是签发给该用户和设备的
	OfflineRejectBadSignature       = "bad_signature"        // 签名验证失败
	OfflineRejectCertExpired        = "cert_expired"         // 消息时间点不在证书有效期（含 3 天宽限）内
	OfflineRejectCertRevoked        = "cert_revoked"         // 消息时间点证书已被吊销
	OfflineRejectRetentionExpired   = "retention_expired"    // 消息时间点早于消息保留期的截止时间，服务端不再保存
	OfflineRejectConvNotFound       = "conv_not_found"       // 会话不存在、是应用会话或群已解散
	OfflineRejectNotMember          = "not_member"           // 发送者在消息时间点不是会话成员
	OfflineRejectSubmitterNotMember = "submitter_not_member" // 提交者既不是发送者也不是会话成员
	OfflineRejectInvalidContent     = "invalid_content"      // 内容不符合 msg.send 的规则（含全员禁言时普通成员发言）；整条拒绝
	OfflineRejectFileMismatch       = "file_mismatch"        // file_id 不存在或与文件描述不一致
	OfflineRejectIDConflict         = "id_conflict"          // 消息 ID 已被别人的消息或别的会话占用
)

// OfflineSyncResponse 是 sync.offline 成功响应的 d。
type OfflineSyncResponse struct {
	// Results 与请求的 Items 一一对应、顺序相同。
	Results []OfflineSyncResult `json:"results"`
}

// OfflineSyncResult 是一条降级消息的补传结果。
type OfflineSyncResult struct {
	// ID 是消息 ID；Raw 无法解析时为空字符串。
	ID string `json:"id"`
	// Result 是结果：created、exists、rejected。
	Result string `json:"result"`
	// ConvID 是会话 ID（能解析时）。
	ConvID int64 `json:"conv_id,omitempty"`
	// Seq 是 created、exists 时的会话序号。
	Seq int64 `json:"seq,omitempty"`
	// HLC 是 created、exists 时入库的 HLC，可能已被纠正为不晚于服务端当前时间。
	HLC string `json:"hlc,omitempty"`
	// FileAttached 为 true 表示本条的 file_id 已绑定到消息上。
	FileAttached bool `json:"file_attached,omitempty"`
	// Reason 是 rejected 时的原因。
	Reason string `json:"reason,omitempty"`
}
