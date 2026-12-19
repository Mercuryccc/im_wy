package stub

// 上传、秒传、分块续传、下载、票据、缩略图、预览：docs/api/http/files.md 的接口桩。
// 文件都放在公共的 s.files 里；文件库文件的权限由 spaces.go 判断，收藏表情的规则在 stickers.go。

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"math/big"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const (
	fileModName        = "file"
	fileDefaultMaxSize = 4 << 30 // 单文件上限默认 4 GB
	fileDefaultChunk   = 8 << 20 // 分块 8 MB
	fileParallel       = 3
	fileUploadTTL      = 7 * 24 * time.Hour
	fileTicketTTL      = 5 * time.Minute
	fileProofLen       = 1 << 20   // 秒传挑战的区间长度上限
	fileTextMax        = 1 << 20   // 文本预览只给前 1 MB
	fileOfficeMax      = 100 << 20 // Office 文件超过 100 MB 不转换
	fileThumbSide      = 400       // 缩略图最长边
	fileNameMax        = 255
	fileSeedMaxID      = 100000 // 示例数据的 ID 都不超过它（newID 从 100001 起）
)

// 预览方式按扩展名决定，见 docs/api/http/files.md「GET /api/v1/files/{file_id}/preview」。
var (
	fileImageExts  = fileExtSet("jpg jpeg png gif webp bmp")
	fileOfficeExts = fileExtSet("doc docx xls xlsx ppt pptx wps et dps")
	fileTextExts   = fileExtSet("txt log md csv json xml yaml yml ini conf sql sh bat ps1 py go java js ts c h cpp cs")
	fileUnsafeExts = fileExtSet("html htm xhtml xht shtml svg svgz mht mhtml")
)

// fileNoticeAccess 是公告附件（purpose 为 notice）的访问权限，按公告模块的 noticeFileAccess 判断：
// bound 为 false 表示文件没存进草稿、也没随公告发布，按“只有上传人”处理；bound 为 true 时 ok 表示 userID 能否访问。
// 写成变量是为了测试里能替换。调用方持有 mu。
var fileNoticeAccess = func(s *Server, userID, fileID int64) (bound, ok bool) { return s.noticeFileAccess(userID, fileID) }

func init() {
	registerModule(module{name: fileModName, routes: fileRoutes})
}

func fileRoutes(s *Server, pub, authed *gin.RouterGroup) {
	authed.GET("/api/v1/files/policy", s.fileHandlePolicy)
	authed.POST("/api/v1/files/uploads", s.fileHandleCreateUpload)
	authed.GET("/api/v1/files/uploads/:upload_id", s.fileHandleGetUpload)
	authed.POST("/api/v1/files/uploads/:upload_id/proof", s.fileHandleProof)
	authed.PUT("/api/v1/files/uploads/:upload_id/chunks/:index", s.fileHandleChunk)
	authed.POST("/api/v1/files/uploads/:upload_id/complete", s.fileHandleComplete)
	authed.DELETE("/api/v1/files/uploads/:upload_id", s.fileHandleCancel)
	authed.GET("/api/v1/files/:file_id", s.fileHandleInfo)
	pub.GET("/api/v1/files/:file_id/download", s.fileHandleDownload) // 浏览器端用票据，不带 Authorization
	authed.POST("/api/v1/files/:file_id/download-ticket", s.fileHandleTicket)
	authed.GET("/api/v1/files/:file_id/thumbnail", s.fileHandleThumbnail)
	authed.GET("/api/v1/files/:file_id/preview", s.fileHandlePreview)
	authed.GET("/api/v1/files/:file_id/preview/content", s.fileHandlePreviewContent)
}

// fileState 是文件模块的状态。文件策略可由管理后台的“消息与文件设置”修改。
type fileState struct {
	maxSize    int64
	typeRule   string
	extensions []string
	chunkSize  int64
	uploads    map[string]*fileUpload // 上传会话 ID → 会话
	tickets    map[string]*fileTicket // 下载票据 → 票据
	refs       map[int64]string       // 聊天文件 ID → 引用它的消息 ID（消息撤回后内容没了，靠它判断 file_gone）
}

type fileUpload struct {
	id        string
	userID    int64
	status    string
	name      string
	size      int64
	sha       string
	purpose   string
	convID    int64
	spaceID   int64
	parentID  *int64
	chunkSize int64
	chunks    map[int][]byte
	challenge *protocol.UploadChallenge
	blob      []byte // 秒传：服务器上已有的相同内容
	file      *protocol.FileInfo
	createdAt time.Time
	expiresAt time.Time
}

func (up *fileUpload) chunkCount() int {
	return int((up.size + up.chunkSize - 1) / up.chunkSize) //nolint:gosec // 块数不超过 4 GB ÷ 分块大小，不会溢出
}

func (up *fileUpload) parent() int64 {
	if up.parentID == nil {
		return 0
	}
	return *up.parentID
}

type fileTicket struct {
	fileID    int64
	userID    int64
	expiresAt time.Time
}

// fileSt 返回文件模块的状态，第一次调用时装入默认的文件策略。调用方持有 mu。
func (s *Server) fileSt() *fileState {
	st := modState[fileState](s, fileModName)
	if st.uploads == nil {
		st.maxSize, st.typeRule, st.extensions, st.chunkSize = fileDefaultMaxSize, protocol.FileTypeRuleBlacklist, []string{}, fileDefaultChunk
		st.uploads, st.tickets, st.refs = map[string]*fileUpload{}, map[string]*fileTicket{}, map[int64]string{}
	}
	return st
}

// ---- 小工具 ----

func fileExtSet(list string) map[string]bool {
	m := map[string]bool{}
	for _, e := range strings.Fields(list) {
		m[e] = true
	}
	return m
}

// fileExt 是文件名最后一个点之后的部分，小写、不带点；没有扩展名时为空。
func fileExt(name string) string {
	return strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
}

func fileIsSHA256(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, r := range v {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func fileSum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fileNameProblem 按文件名规则检查：1～maxLen 个字符，不含 / \ : * ? " < > | 和控制字符；合规时返回空。
func fileNameProblem(name string, maxLen int) string {
	switch {
	case name == "":
		return "required"
	case utf8.RuneCountInString(name) > maxLen:
		return "too_long"
	case !utf8.ValidString(name) || strings.ContainsAny(name, `/\:*?"<>|`):
		return "invalid_char"
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "invalid_char"
		}
	}
	return ""
}

func fileNotFound() *apiError {
	return notFoundMsg("文件不存在，或你无权访问")
}

// filePreviewOf 按 docs/api/http/files.md 的表给出预览状态；接口桩不真的转换，能预览的都直接是 ready。
func filePreviewOf(name string, size int64) protocol.FilePreview {
	ext := fileExt(name)
	switch {
	case fileImageExts[ext]:
		return protocol.FilePreview{Kind: protocol.FilePreviewKindImage, Status: protocol.FilePreviewStatusReady, ContentType: mimeOf(name)}
	case ext == "pdf":
		return protocol.FilePreview{Kind: protocol.FilePreviewKindPDF, Status: protocol.FilePreviewStatusReady, ContentType: "application/pdf"}
	case fileOfficeExts[ext] && size > fileOfficeMax:
		return protocol.FilePreview{Kind: protocol.FilePreviewKindOffice, Status: protocol.FilePreviewStatusUnsupported,
			Reason: protocol.FilePreviewReasonTooLarge}
	case fileOfficeExts[ext]:
		return protocol.FilePreview{Kind: protocol.FilePreviewKindOffice, Status: protocol.FilePreviewStatusReady, ContentType: "application/pdf"}
	case fileTextExts[ext]:
		return protocol.FilePreview{Kind: protocol.FilePreviewKindText, Status: protocol.FilePreviewStatusReady,
			ContentType: "text/plain; charset=utf-8", Truncated: size > fileTextMax}
	case fileUnsafeExts[ext]:
		return protocol.FilePreview{Kind: protocol.FilePreviewKindNone, Status: protocol.FilePreviewStatusUnsupported,
			Reason: protocol.FilePreviewReasonUnsafeType}
	}
	return protocol.FilePreview{Kind: protocol.FilePreviewKindNone, Status: protocol.FilePreviewStatusUnsupported,
		Reason: protocol.FilePreviewReasonTypeUnsupported}
}

// fileThumbStatusOf 是上传完成时的缩略图状态：图片能读出图片头为 ready，读不出为 failed；
// WebP、BMP 标准库不能解码，接口桩用原图代替缩略图，也是 ready。
func fileThumbStatusOf(name string, data []byte) string {
	ext := fileExt(name)
	switch {
	case !fileImageExts[ext]:
		return protocol.FileThumbNone
	case ext == "webp" || ext == "bmp":
		return protocol.FileThumbReady
	}
	if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
		return protocol.FileThumbFailed
	}
	return protocol.FileThumbReady
}

// fileView 是文件对象；预览状态按完整的扩展名表重新计算。
func fileView(f *fileRec) protocol.FileInfo {
	v := f.info
	v.Preview = filePreviewOf(v.Name, v.Size)
	if v.Preview.Kind != protocol.FilePreviewKindImage {
		v.ThumbStatus = protocol.FileThumbNone
	}
	return v
}

// ---- 访问权限 ----

// fileAccess 按 docs/api/http/files.md「访问权限」判断 u 能否访问 f：不能访问返回 not_found，所在消息已撤回返回 file_gone。调用方持有 mu。
func (s *Server) fileAccess(f *fileRec, u *user) *apiError {
	own := f.info.UploaderKind == protocol.SenderUser && f.info.UploaderID == u.id
	switch f.info.Purpose {
	case protocol.FilePurposeChat:
		return s.fileChatAccess(f, u, own)
	case protocol.FilePurposeSpace:
		return s.spaceFileCheck(f, u, own)
	case protocol.FilePurposeNotice:
		bound, ok := fileNoticeAccess(s, u.id, f.info.ID)
		if (!bound && own) || (bound && ok) {
			return nil
		}
	case protocol.FilePurposeSticker: // 收藏的表情图片只有收藏它的人（即这条记录的上传人）能访问
		if own {
			return nil
		}
	}
	return fileNotFound() // 头像、开放接口的文件不经本接口访问
}

// fileChatAccess：还没被消息引用的聊天文件只有上传人能访问；已在消息里的，要求当前是成员且消息在本人可见范围内。
func (s *Server) fileChatAccess(f *fileRec, u *user, own bool) *apiError {
	seq, recalled, ok := s.fileChatRef(f)
	if !ok {
		if own {
			return nil
		}
		return fileNotFound()
	}
	// 退群、被移出后不能访问；群解散后，解散时的成员仍能访问解散前消息里的文件。
	c := s.convs[f.info.ConvID]
	var m *member
	if c != nil {
		m = c.members[u.id]
	}
	if m == nil || (!convActive(m) && m.status != protocol.ConvStatusDissolved) || !convVisible(c, m, seq) {
		return fileNotFound()
	}
	if recalled {
		return fail(http.StatusGone, protocol.CodeFileGone, "文件所在的消息已撤回", details(protocol.FileReasonDetails{Reason: protocol.FileGoneRecalled}))
	}
	return nil
}

// fileChatRef 找引用这个聊天文件的消息（image、file、sticker），返回序号和是否已撤回。
// 示例聊天文件（ID 不超过 fileSeedMaxID）没有对应的消息，视为在会话开头（序号 1）就已发出。调用方持有 mu。
func (s *Server) fileChatRef(f *fileRec) (int64, bool, bool) {
	st := s.fileSt()
	c := s.convs[f.info.ConvID]
	if c == nil {
		return 0, false, false
	}
	if id, ok := st.refs[f.info.ID]; ok {
		if ref, ok := s.msgByID[id]; ok && ref.convID == c.id && ref.seq <= int64(len(c.msgs)) {
			m := c.msgs[ref.seq-1]
			return m.Seq, m.Recalled != nil, true
		}
	}
	for _, m := range c.msgs {
		switch m.Kind {
		case protocol.MsgKindImage, protocol.MsgKindFile, protocol.MsgKindSticker:
		default:
			continue
		}
		var fc struct {
			File protocol.FileRef `json:"file"`
		}
		if m.Recalled == nil && json.Unmarshal(m.Content, &fc) == nil && fc.File.ID == f.info.ID {
			st.refs[f.info.ID] = m.ID
			return m.Seq, false, true
		}
	}
	if f.info.ID <= fileSeedMaxID {
		return 1, false, true
	}
	return 0, false, false
}

// fileGet 读路径参数 file_id 对应的文件，并校验 u 能访问。调用方持有 mu。
func (s *Server) fileGet(c *gin.Context, u *user) (*fileRec, *apiError) {
	id, e := pathID(c, "file_id")
	if e != nil {
		return nil, fileNotFound()
	}
	f := s.files[id]
	if f == nil {
		return nil, fileNotFound()
	}
	if e := s.fileAccess(f, u); e != nil {
		return nil, e
	}
	return f, nil
}

// ---- 策略与上传 ----

func (s *Server) fileHandlePolicy(c *gin.Context) {
	st := s.fileSt()
	reply(c, http.StatusOK, protocol.FilePolicyResponse{
		MaxFileSize:    st.maxSize,
		TypeRule:       st.typeRule,
		Extensions:     append([]string{}, st.extensions...),
		ChunkSize:      st.chunkSize,
		UploadParallel: fileParallel,
	}, nil)
}

// fileCheckFile 按文件策略检查大小和类型；sticker 另按表情的规则（只收图片、不超过 1 MB）。
func (s *Server) fileCheckFile(purpose, name string, size int64) *apiError {
	st := s.fileSt()
	ext := fileExt(name)
	if purpose == protocol.FilePurposeSticker {
		if !stickerExts[ext] {
			return fail(http.StatusBadRequest, protocol.CodeFileTypeNotAllowed, "表情只能是 GIF、PNG、JPG 或 WebP 图片",
				details(protocol.FileTypeNotAllowedDetails{Ext: ext, TypeRule: protocol.FileTypeRuleWhitelist}))
		}
		if size > protocol.StickerMaxBytes {
			return fail(http.StatusRequestEntityTooLarge, protocol.CodeFileTooLarge, "表情图片不能超过 1 MB",
				details(protocol.FileTooLargeDetails{MaxSize: protocol.StickerMaxBytes}))
		}
	}
	if size > st.maxSize {
		return fail(http.StatusRequestEntityTooLarge, protocol.CodeFileTooLarge, "文件超过了单文件大小上限",
			details(protocol.FileTooLargeDetails{MaxSize: st.maxSize}))
	}
	listed := ext != "" && slices.Contains(st.extensions, ext)
	if (st.typeRule == protocol.FileTypeRuleWhitelist && !listed) || (st.typeRule == protocol.FileTypeRuleBlacklist && listed) {
		return fail(http.StatusBadRequest, protocol.CodeFileTypeNotAllowed, "管理员不允许上传这种类型的文件",
			details(protocol.FileTypeNotAllowedDetails{Ext: ext, TypeRule: st.typeRule}))
	}
	return nil
}

// fileCheckTarget 按用途检查目标和权限：chat 要求是会话成员，space 要求目录可写、容量够，notice 要求能发布公告。
func (s *Server) fileCheckTarget(u *user, purpose string, convID, spaceID, parentID, size int64) *apiError {
	switch purpose {
	case protocol.FilePurposeChat:
		c := s.convs[convID]
		if c == nil {
			return notFoundMsg("会话不存在")
		}
		if m := c.members[u.id]; m == nil || !convActive(m) {
			return fail(http.StatusForbidden, protocol.CodeNotMember, "你不是这个会话的成员", nil)
		}
	case protocol.FilePurposeSpace:
		return s.spaceUploadCheck(u, spaceID, parentID, size)
	case protocol.FilePurposeNotice:
		if !isSysadmin(u) && len(s.adminDepts(u)) == 0 {
			return forbidden("只有系统管理员和部门管理员可以上传公告附件")
		}
	}
	return nil
}

func (s *Server) fileHandleCreateUpload(c *gin.Context) {
	var req protocol.UploadCreateRequest
	if !bindJSON(c, &req) {
		return
	}
	up, created, e := s.fileCreateUpload(s.curUser(c), req)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	reply(c, status, fileUploadView(up), nil)
}

func (s *Server) fileCreateUpload(u *user, req protocol.UploadCreateRequest) (*fileUpload, bool, *apiError) {
	fields := map[string]any{}
	if p := fileNameProblem(req.Name, fileNameMax); p != "" {
		fields["name"] = p
	}
	if req.Size < 1 {
		fields["size"] = "invalid"
	}
	if !fileIsSHA256(req.SHA256) {
		fields["sha256"] = "invalid"
	}
	var parent int64
	switch req.Purpose {
	case protocol.FilePurposeChat:
		if req.ConvID <= 0 {
			fields["conv_id"] = "required"
		}
	case protocol.FilePurposeSpace:
		if req.SpaceID <= 0 {
			fields["space_id"] = "required"
		}
		if req.ParentID != nil {
			parent = *req.ParentID
		}
		if parent < 0 {
			fields["parent_id"] = "invalid"
		}
	case protocol.FilePurposeNotice, protocol.FilePurposeSticker:
	case "":
		fields["purpose"] = "required"
	default: // avatar 由上传头像的接口建立，open 只由开放接口创建
		fields["purpose"] = "invalid"
	}
	if len(fields) > 0 {
		return nil, false, invalidRequest(fields)
	}
	if e := s.fileCheckFile(req.Purpose, req.Name, req.Size); e != nil {
		return nil, false, e
	}
	if e := s.fileCheckTarget(u, req.Purpose, req.ConvID, req.SpaceID, parent, req.Size); e != nil {
		return nil, false, e
	}

	st := s.fileSt()
	now := s.now().UTC().Truncate(time.Millisecond)
	up := &fileUpload{userID: u.id, name: req.Name, size: req.Size, sha: req.SHA256, purpose: req.Purpose}
	switch req.Purpose {
	case protocol.FilePurposeChat:
		up.convID = req.ConvID
	case protocol.FilePurposeSpace:
		up.spaceID, up.parentID = req.SpaceID, req.ParentID
	}
	// 同一个人、相同内容、相同用途和目标，有未过期、未完成的会话时取回原会话。
	for _, old := range st.uploads {
		if old.userID == u.id && old.sha == up.sha && old.size == up.size && old.purpose == up.purpose &&
			old.convID == up.convID && old.spaceID == up.spaceID && old.parent() == up.parent() &&
			old.status != protocol.UploadStatusCompleted && now.Before(old.expiresAt) {
			old.name = req.Name
			return old, false, nil
		}
	}
	up.id = "up_" + rand.Text()
	up.status = protocol.UploadStatusUploading
	up.chunkSize = st.chunkSize
	up.chunks = map[int][]byte{}
	up.createdAt, up.expiresAt = now, now.Add(fileUploadTTL)
	for _, f := range s.files {
		if f.info.SHA256 == up.sha && f.info.Size == up.size && int64(len(f.data)) == up.size {
			up.status, up.blob, up.challenge = protocol.UploadStatusChallenge, f.data, fileNewChallenge(up.size)
			break
		}
	}
	st.uploads[up.id] = up
	return up, true, nil
}

// fileNewChallenge 生成秒传挑战：区间长度 min(文件大小, 1 MB)，起点随机，nonce 16 字节。
func fileNewChallenge(size int64) *protocol.UploadChallenge {
	length := min(size, fileProofLen)
	offset := int64(0)
	if n, err := rand.Int(rand.Reader, big.NewInt(size-length+1)); err == nil {
		offset = n.Int64()
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	return &protocol.UploadChallenge{Offset: offset, Length: length, Nonce: base64.StdEncoding.EncodeToString(nonce)}
}

func fileUploadView(up *fileUpload) protocol.UploadSession {
	bitmap := make([]byte, (up.chunkCount()+7)/8)
	for i := range up.chunks {
		bitmap[i/8] |= 0x80 >> (i % 8)
	}
	return protocol.UploadSession{
		UploadID:      up.id,
		Status:        up.status,
		Name:          up.name,
		Size:          up.size,
		SHA256:        up.sha,
		Purpose:       up.purpose,
		ConvID:        up.convID,
		SpaceID:       up.spaceID,
		ParentID:      up.parentID,
		ChunkSize:     up.chunkSize,
		ChunkCount:    up.chunkCount(),
		Received:      base64.StdEncoding.EncodeToString(bitmap),
		ReceivedCount: len(up.chunks),
		Parallel:      fileParallel,
		Challenge:     up.challenge,
		File:          up.file,
		CreatedAt:     up.createdAt,
		ExpiresAt:     up.expiresAt,
	}
}

// fileUploadOf 读路径参数 upload_id 对应的本人的上传会话。调用方持有 mu。
func (s *Server) fileUploadOf(c *gin.Context, u *user) (*fileUpload, *apiError) {
	up := s.fileSt().uploads[c.Param("upload_id")]
	if up == nil || up.userID != u.id {
		return nil, notFoundMsg("上传会话不存在")
	}
	if s.now().After(up.expiresAt) {
		return nil, fail(http.StatusGone, protocol.CodeFileUploadExpired, "上传会话已过期，请重新上传", nil)
	}
	return up, nil
}

func fileConflict(msg, status string) *apiError {
	return fail(http.StatusConflict, protocol.CodeConflict, msg, map[string]any{"status": status})
}

func (s *Server) fileHandleGetUpload(c *gin.Context) {
	up, e := s.fileUploadOf(c, s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, fileUploadView(up), nil)
}

func (s *Server) fileHandleProof(c *gin.Context) {
	var req protocol.UploadProofRequest
	if !bindJSON(c, &req) {
		return
	}
	u := s.curUser(c)
	up, e := s.fileUploadOf(c, u)
	if e == nil {
		e = s.fileProof(u, up, req)
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, fileUploadView(up), nil)
}

func (s *Server) fileProof(u *user, up *fileUpload, req protocol.UploadProofRequest) *apiError {
	if !fileIsSHA256(req.SHA256) {
		return badField("sha256", "invalid")
	}
	if up.status != protocol.UploadStatusChallenge {
		return fileConflict("这个上传不在等待秒传应答的状态", up.status)
	}
	ch := up.challenge
	nonce, _ := base64.StdEncoding.DecodeString(ch.Nonce)
	h := sha256.New()
	h.Write(nonce)
	h.Write(up.blob[ch.Offset : ch.Offset+ch.Length])
	if hex.EncodeToString(h.Sum(nil)) != req.SHA256 {
		// 每个会话只有一次应答机会，答错转为分块上传。
		up.status, up.challenge, up.blob = protocol.UploadStatusUploading, nil, nil
		return fail(http.StatusBadRequest, protocol.CodeFileUploadProofFailed, "秒传校验没有通过，请改为分块上传", nil)
	}
	if e := s.fileRecheck(u, up); e != nil {
		return e
	}
	s.fileFinish(u, up, up.blob) // 同一份内容，不重复存储
	return nil
}

// fileRecheck 是秒传应答、完成上传时再查一次文件策略和用途对应的权限、容量。
func (s *Server) fileRecheck(u *user, up *fileUpload) *apiError {
	if e := s.fileCheckFile(up.purpose, up.name, up.size); e != nil {
		return e
	}
	return s.fileCheckTarget(u, up.purpose, up.convID, up.spaceID, up.parent(), up.size)
}

// fileFinish 登记文件记录，会话转为 completed。
func (s *Server) fileFinish(u *user, up *fileUpload, data []byte) {
	now := s.now().UTC().Truncate(time.Millisecond)
	f := s.addFile(0, up.name, up.purpose, protocol.SenderUser, u.id, up.convID, up.spaceID, data, now)
	f.info.ThumbStatus = fileThumbStatusOf(up.name, data)
	info := fileView(f)
	up.status, up.challenge, up.blob, up.file = protocol.UploadStatusCompleted, nil, nil, &info
	for i := range up.chunks {
		up.chunks[i] = nil // 内容已进文件记录，只保留位图
	}
}

func (s *Server) fileHandleChunk(c *gin.Context) {
	u := s.curUser(c)
	up, e := s.fileUploadOf(c, u)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	resp, e := s.fileChunk(c, up)
	reply(c, http.StatusOK, resp, e)
}

func (s *Server) fileChunk(c *gin.Context, up *fileUpload) (*protocol.UploadChunkResponse, *apiError) {
	if up.status == protocol.UploadStatusCompleted {
		return nil, fileConflict("这个上传已经完成", up.status)
	}
	idx, err := strconv.Atoi(c.Param("index"))
	if err != nil || idx < 0 || idx >= up.chunkCount() {
		return nil, badField("index", "out_of_range")
	}
	sum := c.GetHeader(protocol.UploadChunkSHA256Header)
	if !fileIsSHA256(sum) {
		reason := "invalid"
		if sum == "" {
			reason = "required"
		}
		return nil, badField(protocol.UploadChunkSHA256Header, reason)
	}
	if c.Request.ContentLength > up.chunkSize {
		return nil, fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "分块超过了分块大小", nil)
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, up.chunkSize+1))
	if err != nil {
		return nil, badField("body", "unreadable")
	}
	if int64(len(body)) > up.chunkSize {
		return nil, fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "分块超过了分块大小", nil)
	}
	if want := min(up.chunkSize, up.size-int64(idx)*up.chunkSize); int64(len(body)) != want {
		return nil, badField("body", "wrong_length")
	}
	if fileSum(body) != sum {
		return nil, fail(http.StatusBadRequest, protocol.CodeFileChunkHashMismatch, "这一块的内容与校验值不符，请重传这一块", nil)
	}
	if up.status == protocol.UploadStatusChallenge { // 不应答、直接传分块：取消挑战
		up.status, up.challenge, up.blob = protocol.UploadStatusUploading, nil, nil
	}
	if _, ok := up.chunks[idx]; !ok {
		up.chunks[idx] = body
	}
	return &protocol.UploadChunkResponse{Index: idx, ReceivedCount: len(up.chunks), ChunkCount: up.chunkCount()}, nil
}

func (s *Server) fileHandleComplete(c *gin.Context) {
	u := s.curUser(c)
	up, e := s.fileUploadOf(c, u)
	if e == nil {
		e = s.fileComplete(u, up)
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, fileUploadView(up), nil)
}

func (s *Server) fileComplete(u *user, up *fileUpload) *apiError {
	if up.status == protocol.UploadStatusCompleted {
		return nil // 重复调用返回同一结果
	}
	if missing := up.chunkCount() - len(up.chunks); missing > 0 {
		return fail(http.StatusConflict, protocol.CodeFileUploadIncomplete, fmt.Sprintf("还有 %d 块没有收到", missing),
			details(protocol.FileUploadIncompleteDetails{MissingCount: missing}))
	}
	if e := s.fileRecheck(u, up); e != nil {
		return e // 容量不足时会话保留，腾出空间后可再完成
	}
	data := make([]byte, 0, up.size)
	for i := range up.chunkCount() {
		data = append(data, up.chunks[i]...)
	}
	if fileSum(data) != up.sha {
		delete(s.fileSt().uploads, up.id)
		return fail(http.StatusUnprocessableEntity, protocol.CodeFileHashMismatch, "文件内容与声明的 SHA-256 不符，请重新上传", nil)
	}
	s.fileFinish(u, up, data)
	return nil
}

func (s *Server) fileHandleCancel(c *gin.Context) {
	st := s.fileSt()
	up := st.uploads[c.Param("upload_id")]
	if up != nil && up.userID == s.curUser(c).id {
		if up.status == protocol.UploadStatusCompleted {
			reply(c, 0, nil, fileConflict("文件已上传完成，不能取消", up.status))
			return
		}
		delete(st.uploads, up.id)
	}
	c.Status(http.StatusNoContent)
}

// ---- 文件信息、下载、缩略图、预览 ----

func (s *Server) fileHandleInfo(c *gin.Context) {
	f, e := s.fileGet(c, s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, fileView(f), nil)
}

func (s *Server) fileHandleDownload(c *gin.Context) {
	var u *user
	if ticket := c.Query("ticket"); ticket != "" {
		st := s.fileSt()
		t := st.tickets[ticket]
		delete(st.tickets, ticket) // 第一次下载请求到达时即作废
		if t == nil || strconv.FormatInt(t.fileID, 10) != c.Param("file_id") || s.now().After(t.expiresAt) {
			reply(c, 0, nil, fail(http.StatusForbidden, protocol.CodeFileDownloadTicketInvalid, "下载链接已失效，请重新点下载", nil))
			return
		}
		u = s.users[t.userID] // 按签发人的身份重新校验权限
	} else {
		sess, e := s.sessionFor(bearer(c))
		if e == nil && s.users[sess.userID].mustChange {
			e = fail(http.StatusForbidden, protocol.CodePasswordChangeRequired, "请先修改密码", nil)
		}
		if e != nil {
			reply(c, 0, nil, e)
			return
		}
		u = s.users[sess.userID]
	}
	f, e := s.fileGet(c, u)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	fileServe(c, f.data, "application/octet-stream", f.info.Name, `"`+f.info.SHA256+`"`)
}

func (s *Server) fileHandleTicket(c *gin.Context) {
	u := s.curUser(c)
	f, e := s.fileGet(c, u)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	t := "dt_" + rand.Text()
	exp := s.now().UTC().Truncate(time.Millisecond).Add(fileTicketTTL)
	s.fileSt().tickets[t] = &fileTicket{fileID: f.info.ID, userID: u.id, expiresAt: exp}
	reply(c, http.StatusOK, protocol.FileDownloadTicketResponse{
		Ticket:    t,
		URL:       fmt.Sprintf("/api/v1/files/%d/download?ticket=%s", f.info.ID, t),
		ExpiresAt: exp,
	}, nil)
}

func fileUnavailable(msg, reason string) *apiError {
	return fail(http.StatusConflict, protocol.CodeFilePreviewUnavailable, msg, details(protocol.FileReasonDetails{Reason: reason}))
}

func (s *Server) fileHandleThumbnail(c *gin.Context) {
	f, e := s.fileGet(c, s.curUser(c))
	if e == nil && filePreviewOf(f.info.Name, f.info.Size).Kind != protocol.FilePreviewKindImage {
		e = fileUnavailable("这个文件不是图片，没有缩略图", protocol.FilePreviewReasonTypeUnsupported)
	}
	if e == nil && f.info.ThumbStatus == protocol.FileThumbFailed {
		e = fileUnavailable("缩略图生成失败", protocol.FilePreviewReasonConvertFailed)
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	data, ctype, err := fileThumbnail(f)
	if err != nil {
		reply(c, 0, nil, fileUnavailable("缩略图生成失败", protocol.FilePreviewReasonConvertFailed))
		return
	}
	fileServe(c, data, ctype, f.info.Name, "")
}

// fileThumbnail 生成缩略图：最长边 400 像素（小图不放大），透明背景填白色，JPEG；GIF 取第一帧。
func fileThumbnail(f *fileRec) ([]byte, string, error) {
	img, _, err := image.Decode(bytes.NewReader(f.data))
	if err != nil {
		if ext := fileExt(f.info.Name); ext == "webp" || ext == "bmp" {
			return f.data, f.info.Mime, nil // 标准库不能解码，接口桩用原图代替
		}
		return nil, "", err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	tw, th := w, h
	switch {
	case w <= fileThumbSide && h <= fileThumbSide:
	case w >= h:
		tw, th = fileThumbSide, max(1, h*fileThumbSide/w)
	default:
		tw, th = max(1, w*fileThumbSide/h), fileThumbSide
	}
	rect := image.Rect(0, 0, tw, th)
	scaled := image.NewRGBA(rect)
	for y := range th {
		for x := range tw {
			scaled.Set(x, y, img.At(b.Min.X+x*w/tw, b.Min.Y+y*h/th))
		}
	}
	out := image.NewRGBA(rect)
	draw.Draw(out, rect, image.White, image.Point{}, draw.Src)
	draw.Draw(out, rect, scaled, image.Point{}, draw.Over)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: 80}); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/jpeg", nil
}

func (s *Server) fileHandlePreview(c *gin.Context) {
	f, e := s.fileGet(c, s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, filePreviewOf(f.info.Name, f.info.Size), nil)
}

func (s *Server) fileHandlePreviewContent(c *gin.Context) {
	f, e := s.fileGet(c, s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	pv := filePreviewOf(f.info.Name, f.info.Size)
	if pv.Status != protocol.FilePreviewStatusReady {
		reply(c, 0, nil, fileUnavailable("暂不支持预览，请下载查看", pv.Reason))
		return
	}
	data := f.data
	switch pv.Kind {
	case protocol.FilePreviewKindOffice: // 不真的转换，返回一页写着文件 ID 的 PDF
		data = samplePDF(fmt.Sprintf("Office preview of file %d (stub)", f.info.ID))
	case protocol.FilePreviewKindText:
		data = fileTextPreview(f.data)
	}
	fileServe(c, data, pv.ContentType, f.info.Name, `"`+fileSum(data)+`"`)
}

// fileTextPreview 取前 1 MB，截在完整字符处；不是合法 UTF-8 的字节替换成 U+FFFD（不按 GB18030 解码）。
func fileTextPreview(data []byte) []byte {
	b := data
	if len(b) > fileTextMax {
		b = b[:fileTextMax]
		i := len(b) - 1
		for i > 0 && len(b)-i < utf8.UTFMax && !utf8.RuneStart(b[i]) {
			i--
		}
		if !utf8.FullRune(b[i:]) {
			b = b[:i]
		}
	}
	if !utf8.Valid(b) {
		return []byte(strings.ToValidUTF8(string(b), "�"))
	}
	return b
}

// fileServe 写文件字节：attachment、nosniff、no-store，支持单段 Range；If-Range 与 etag 不符时返回整个文件。
func fileServe(c *gin.Context, data []byte, ctype, name, etag string) {
	size := int64(len(data))
	start, end, status := int64(0), size-1, http.StatusOK
	if rh := c.GetHeader("Range"); rh != "" && (c.GetHeader("If-Range") == "" || c.GetHeader("If-Range") == etag) {
		a, b, use, bad := fileParseRange(rh, size)
		if bad {
			c.Header("Content-Range", fmt.Sprintf("bytes */%d", size))
			reply(c, 0, nil, fail(http.StatusRequestedRangeNotSatisfiable, protocol.CodeFileRangeNotSatisfiable,
				"请求的范围超出了文件大小", details(protocol.FileRangeDetails{Size: size})))
			return
		}
		if use {
			start, end, status = a, b, http.StatusPartialContent
			c.Header("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, size))
		}
	}
	body := data[start : end+1]
	c.Header("Content-Disposition", fileDisposition(name))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "no-store")
	c.Header("Accept-Ranges", "bytes")
	if etag != "" {
		c.Header("ETag", etag)
	}
	c.Header("Content-Length", strconv.Itoa(len(body)))
	c.Data(status, ctype, body)
}

// fileParseRange 解析单段 Range，返回区间、是否采用、是否超出文件。多段或格式不对时不采用，返回整个文件。
func fileParseRange(h string, size int64) (int64, int64, bool, bool) {
	spec, ok := strings.CutPrefix(h, "bytes=")
	if !ok || strings.Contains(spec, ",") {
		return 0, 0, false, false
	}
	a, b, ok := strings.Cut(strings.TrimSpace(spec), "-")
	if !ok {
		return 0, 0, false, false
	}
	if a == "" { // 最后 n 个字节
		n, err := strconv.ParseInt(b, 10, 64)
		switch {
		case err != nil || n < 0:
			return 0, 0, false, false
		case n == 0:
			return 0, 0, false, true
		}
		return max(size-n, 0), size - 1, true, false
	}
	start, err := strconv.ParseInt(a, 10, 64)
	if err != nil || start < 0 {
		return 0, 0, false, false
	}
	end := size - 1
	if b != "" {
		e, err := strconv.ParseInt(b, 10, 64)
		if err != nil || e < start {
			return 0, 0, false, false
		}
		end = min(e, size-1)
	}
	if start >= size {
		return 0, 0, false, true
	}
	return start, end, true, false
}

// fileDisposition 是 attachment 的 Content-Disposition：ASCII 回退名（其他字符换成 _）加 RFC 5987 编码的原名。
func fileDisposition(name string) string {
	var ascii, enc strings.Builder
	for _, r := range name {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			ascii.WriteByte('_')
		} else {
			ascii.WriteRune(r)
		}
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.IndexByte("!#$&+-.^_`|~", ch) >= 0 {
			enc.WriteByte(ch)
		} else {
			fmt.Fprintf(&enc, "%%%02X", ch)
		}
	}
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii.String(), enc.String())
}
