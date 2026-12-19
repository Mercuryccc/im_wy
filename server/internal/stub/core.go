package stub

// 各模块接口桩共用的部分：模块登记、加锁与登录校验、分页、示例组织与文件、推送。
//
// 写一个模块的接口桩：
//   - 新建 <模块>.go，在 init 里调用 registerModule；不改本文件、stub.go 和其他模块的文件。
//   - 路由挂在 routes 给的 pub（不要求登录）或 authed（要求登录且已改过初始密码）上，写完整路径；
//     处理函数已在 mu 锁内执行，不要再加锁。用 s.curUser(c) 取当前用户，用 reply 写响应。
//   - 模块自己的数据放在自定义的结构体里，用 modState 取；公共数据（人员、部门、文件、会话）直接读写 Server 的字段。
//   - 包级标识符（类型、函数、变量、常量、Server 的方法、测试函数）都以模块名开头，避免和其他模块重名。

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// module 是一个模块的接口桩。
type module struct {
	// name 是模块名，也是 modState 的键。
	name string
	// seed 在公共示例数据装好之后调用，装入本模块的示例数据；可为 nil。
	seed func(s *Server)
	// routes 挂本模块的路由；pub 不要求登录，authed 要求登录且已改过初始密码，处理函数都在 mu 锁内执行。
	routes func(s *Server, pub, authed *gin.RouterGroup)
	// frames 是本模块处理的 WebSocket 请求帧，键为帧类型；在 mu 锁内调用。
	frames map[string]frameHandler
}

// frameHandler 处理一个 WebSocket 请求帧，返回响应的 d 或错误；在 mu 锁内调用。
type frameHandler func(s *Server, conn *wsConn, raw json.RawMessage) (any, *apiError)

var modules []module

// registerModule 登记一个模块，在模块文件的 init 里调用。
func registerModule(m module) {
	modules = append(modules, m)
}

// modState 返回模块 name 的状态，第一次调用时新建；调用方持有 mu（seed 和处理函数里都满足）。
func modState[T any](s *Server, name string) *T {
	if v, ok := s.mods[name]; ok {
		return v.(*T)
	}
	v := new(T)
	s.mods[name] = v
	return v
}

// newID 分配一个新的数字 ID（会话、文件、公告等新建的对象），从 100001 起，与示例数据不重。调用方持有 mu。
func (s *Server) newID() int64 {
	s.lastID++
	return s.lastID
}

// ---- 加锁与登录 ----

const ctxSession = "stub.session"

func (s *Server) withLock(c *gin.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c.Next()
}

// requireLogin 校验访问令牌；必须先改初始密码的账号返回 password_change_required。
func (s *Server) requireLogin(c *gin.Context) {
	sess, e := s.sessionFor(bearer(c))
	if e == nil && s.users[sess.userID].mustChange {
		e = fail(http.StatusForbidden, protocol.CodePasswordChangeRequired, "请先修改密码", nil)
	}
	if e != nil {
		reply(c, 0, nil, e)
		c.Abort()
		return
	}
	c.Set(ctxSession, sess)
	c.Next()
}

// curSession 返回当前请求的会话，只能在 authed 组的处理函数里用。
func curSession(c *gin.Context) *session {
	return c.MustGet(ctxSession).(*session)
}

// curUser 返回当前登录的用户，只能在 authed 组的处理函数里用。
func (s *Server) curUser(c *gin.Context) *user {
	return s.users[curSession(c).userID]
}

// ---- 错误与请求参数 ----

func forbidden(msg string) *apiError {
	return fail(http.StatusForbidden, protocol.CodeForbidden, msg, nil)
}

func notFoundMsg(msg string) *apiError {
	return fail(http.StatusNotFound, protocol.CodeNotFound, msg, nil)
}

func conflictMsg(msg string) *apiError {
	return fail(http.StatusConflict, protocol.CodeConflict, msg, nil)
}

// ptrOf 返回 v 的指针，用于协议里“可缺省、出现时可以是 false、0 或空数组”的指针字段。
func ptrOf[T any](v T) *T { return &v }

// badField 是 invalid_request，details.fields 里只有一个字段。
func badField(field, reason string) *apiError {
	return invalidRequest(map[string]any{field: reason})
}

// pathID 读路径参数里的数字 ID；不是正整数时按 not_found 处理。
func pathID(c *gin.Context, name string) (int64, *apiError) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, notFoundMsg("对象不存在")
	}
	return id, nil
}

// bindQuery 读查询参数到 v（按 form 标签）；格式不对时写 invalid_request 并返回 false。
func bindQuery(c *gin.Context, v any) bool {
	if err := c.ShouldBindQuery(v); err != nil {
		reply(c, 0, nil, invalidRequest(map[string]any{"query": "invalid"}))
		return false
	}
	return true
}

// ---- 分页 ----

const (
	pageDefaultLimit = 50
	pageMaxLimit     = 200
)

// page 按查询参数 limit、cursor 取一页（见 docs/api/README.md「分页」），返回这一页和下一页的游标。
// 游标是接口桩自己的格式（偏移量），客户端只应原样传回。
func page[T any](c *gin.Context, items []T) ([]T, string, *apiError) {
	limit := pageDefaultLimit
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > pageMaxLimit {
			return nil, "", badField("limit", "out_of_range")
		}
		limit = n
	}
	start := 0
	if v := c.Query("cursor"); v != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(v, "c"))
		if err != nil || !strings.HasPrefix(v, "c") || n < 0 {
			return nil, "", badField("cursor", "invalid")
		}
		start = n
	}
	if start >= len(items) {
		return []T{}, "", nil
	}
	end := min(start+limit, len(items))
	next := ""
	if end < len(items) {
		next = "c" + strconv.Itoa(end)
	}
	return items[start:end], next, nil
}

// ---- 组织 ----

type dept struct {
	id          int64
	parentID    int64 // 0 表示顶级部门
	name        string
	sort        int
	leaderIDs   []int64
	groupConvID int64 // 部门群；没有时为 0
}

// seedOrg 装入示例部门和人员，与 docs/api/stub.md「示例账号」「示例部门」一致。
func (s *Server) seedOrg() {
	for _, d := range []*dept{
		{id: 1, name: "本单位"},
		{id: 4, parentID: 1, name: "综合办公室", sort: 1},
		{id: 3, parentID: 1, name: "信息技术部", sort: 2, leaderIDs: []int64{12, 21}, groupConvID: 1024},
		{id: 7, parentID: 1, name: "保卫处", sort: 3},
		{id: 32, parentID: 3, name: "运维组", sort: 1},
		{id: 33, parentID: 3, name: "网络与安全组", sort: 2},
	} {
		s.depts[d.id] = d
	}

	created := s.now().UTC().Truncate(time.Minute).Add(-90 * 24 * time.Hour)
	it := &protocol.DeptRef{ID: 3, Name: "信息技术部"}
	ms := func(deptID int64, title string, sort int) protocol.OrgMembership {
		return protocol.OrgMembership{DeptID: deptID, Title: title, Sort: sort}
	}
	for _, u := range []*user{
		{
			id: 9, username: "IT0021", name: "王强", pinyin: "wangqiang", initials: "wq",
			roles: []protocol.AuthRole{{Role: protocol.AuthRoleSysadmin}},
			depts: []protocol.OrgMembership{ms(3, "工程师", 5)}, phone: "13800000021", extension: "8021", office: "三楼 305",
			signature: "有事直接发消息",
		},
		{
			id: 21, username: "IT0002", name: "李娜", pinyin: "lina", initials: "ln",
			roles: []protocol.AuthRole{{Role: protocol.AuthRoleDeptAdmin, Dept: it}},
			depts: []protocol.OrgMembership{ms(3, "部门副主任", 2), ms(4, "部门副主任", 5)},
			phone: "13800000002", extension: "8002", office: "三楼 309", hidden: []string{protocol.OrgFieldPhone},
		},
		{
			id: 12, username: "IT0010", name: "赵磊", pinyin: "zhaolei", initials: "zl",
			depts: []protocol.OrgMembership{ms(3, "部门主任", 1)}, phone: "13800000010", extension: "8001", office: "三楼 301",
			hidden: []string{protocol.OrgFieldPhone},
		},
		{
			id: 17, username: "IT0012", name: "张伟", pinyin: "zhangwei", initials: "zw",
			depts: []protocol.OrgMembership{ms(32, "运维工程师", 1)}, phone: "13800000012", extension: "8012",
		},
		{
			id: 19, username: "IT0019", name: "吴昊", pinyin: "wuhao", initials: "wh",
			depts: []protocol.OrgMembership{ms(33, "网络工程师", 1)}, phone: "13800000019",
		},
		{
			id: 31, username: "IT0031", name: "刘洋", pinyin: "liuyang", initials: "ly", mustChange: true,
			depts: []protocol.OrgMembership{ms(3, "实习生", 9)},
		},
		{
			id: 35, username: "IT0035", name: "陈静", pinyin: "chenjing", initials: "cj", disabled: true,
			depts: []protocol.OrgMembership{ms(3, "", 8)},
		},
		{
			id: 41, username: "BG0041", name: "周敏", pinyin: "zhoumin", initials: "zm",
			depts: []protocol.OrgMembership{ms(4, "主任", 1)}, phone: "13800000041", extension: "8100", office: "二楼 201",
		},
		{
			id: 51, username: "BW0051", name: "吴刚", pinyin: "wugang", initials: "wg",
			depts: []protocol.OrgMembership{ms(7, "科长", 1)}, phone: "13800000051",
		},
	} {
		u.password = samplePassword
		u.depts[0].Primary = true
		u.createdAt = created
		if u.roles == nil {
			u.roles = []protocol.AuthRole{}
		}
		s.users[u.id] = u
		s.byName[u.username] = u
	}
}

func isSysadmin(u *user) bool {
	for _, r := range u.roles {
		if r.Role == protocol.AuthRoleSysadmin {
			return true
		}
	}
	return false
}

// adminDepts 返回 u 作为部门管理员能管的部门（含全部下级部门）；不是部门管理员时为空。
func (s *Server) adminDepts(u *user) []int64 {
	var ids []int64
	for _, r := range u.roles {
		if r.Role == protocol.AuthRoleDeptAdmin && r.Dept != nil {
			ids = append(ids, s.subDepts(r.Dept.ID)...)
		}
	}
	return ids
}

// subDepts 返回部门 id 和它的全部下级部门，按 ID 升序。
func (s *Server) subDepts(id int64) []int64 {
	ids := []int64{id}
	for i := 0; i < len(ids); i++ {
		for _, d := range s.depts {
			if d.parentID == ids[i] {
				ids = append(ids, d.id)
			}
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// primaryDept 返回 u 的主部门 ID。
func primaryDept(u *user) int64 {
	for _, m := range u.depts {
		if m.Primary {
			return m.DeptID
		}
	}
	return 0
}

// inDepts 判断 u 是否属于 ids 里的某个部门（任一任职）。
func inDepts(u *user, ids []int64) bool {
	for _, m := range u.depts {
		for _, id := range ids {
			if m.DeptID == id {
				return true
			}
		}
	}
	return false
}

func (s *Server) userRef(id int64) protocol.UserRef {
	if u := s.users[id]; u != nil {
		return protocol.UserRef{ID: u.id, DisplayName: u.name}
	}
	return protocol.UserRef{ID: id}
}

func (s *Server) deptRef(id int64) protocol.DeptRef {
	if d := s.depts[id]; d != nil {
		return protocol.DeptRef{ID: d.id, Name: d.name}
	}
	return protocol.DeptRef{ID: id}
}

// sortedUsers 返回全部人员（含已停用），按 ID 升序。
func (s *Server) sortedUsers() []*user {
	us := make([]*user, 0, len(s.users))
	for _, u := range s.users {
		us = append(us, u)
	}
	sort.Slice(us, func(i, j int) bool { return us[i].id < us[j].id })
	return us
}

// ---- 文件 ----

// fileRec 是一个文件：信息和内容。
type fileRec struct {
	info protocol.FileInfo
	data []byte
}

// mimeTypes 是按扩展名确定的 MIME 类型；不在表里的为 application/octet-stream。
var mimeTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".bmp":  "image/bmp",
	".pdf":  "application/pdf",
	".txt":  "text/plain; charset=utf-8",
	".log":  "text/plain; charset=utf-8",
	".md":   "text/markdown; charset=utf-8",
	".doc":  "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt":  "application/vnd.ms-powerpoint",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".wps":  "application/vnd.ms-works",
	".zip":  "application/zip",
	".gz":   "application/gzip",
}

func mimeOf(name string) string {
	if m, ok := mimeTypes[strings.ToLower(path.Ext(name))]; ok {
		return m
	}
	return "application/octet-stream"
}

// addFile 登记一个文件；id 为 0 时用 newID 分配。uploaderKind 为 protocol.SenderUser 或 protocol.SenderApp。调用方持有 mu。
func (s *Server) addFile(id int64, name, purpose, uploaderKind string, uploaderID, convID, spaceID int64,
	data []byte, at time.Time) *fileRec {
	if id == 0 {
		id = s.newID()
	}
	sum := sha256.Sum256(data)
	preview, thumb := filePreviewOf(name, int64(len(data))), fileThumbStatusOf(name, data) // 规则在 files.go
	f := &fileRec{data: data, info: protocol.FileInfo{
		ID:           id,
		Name:         name,
		Size:         int64(len(data)),
		Mime:         mimeOf(name),
		SHA256:       hex.EncodeToString(sum[:]),
		Purpose:      purpose,
		ConvID:       convID,
		SpaceID:      spaceID,
		UploaderKind: uploaderKind,
		UploaderID:   uploaderID,
		CreatedAt:    at.UTC().Truncate(time.Millisecond),
		ThumbStatus:  thumb,
		Preview:      preview,
	}}
	s.files[id] = f
	return f
}

// seedFiles 装入示例文件，与 docs/api/stub.md「示例文件」一致。内容是接口桩生成的：图片是真图片，
// PDF 是只有一页的真 PDF，Office 文件和压缩包只是占位字节（下载能拿到，但用 Office 打不开）。
func (s *Server) seedFiles() {
	at := s.now().UTC().Truncate(time.Minute).Add(-3 * 24 * time.Hour)
	office := func(name string) []byte {
		return []byte("接口桩示例文件：" + name + "。这不是真正的 Office 文件，只用于联调下载、预览和列表。\n")
	}
	s.addFile(5121, "元旦值班表模板.xlsx", protocol.FilePurposeNotice, protocol.SenderUser, 41, 0, 0, office("元旦值班表模板.xlsx"), at)
	s.addFile(5200, "V1 技术设计.docx", protocol.FilePurposeChat, protocol.SenderUser, 21, 1024, 0, office("V1 技术设计.docx"), at)
	s.addFile(5201, "网络拓扑.pdf", protocol.FilePurposeChat, protocol.SenderUser, 17, 1024, 0, samplePDF("Network topology (stub)"), at)
	s.addFile(5202, "机房照片.png", protocol.FilePurposeChat, protocol.SenderUser, 17, 2048, 0, samplePNG(640, 480), at)
	s.addFile(5203, "巡检记录.txt", protocol.FilePurposeChat, protocol.SenderUser, 17, 2048, 0,
		[]byte("12 月 15 日机房巡检：温度 22℃，湿度 45%，UPS 正常，两台服务器指示灯正常。\n"), at)
	s.addFile(5204, "现场照片.zip", protocol.FilePurposeChat, protocol.SenderUser, 9, 1101, 0, []byte("PK\x05\x06"+strings.Repeat("\x00", 18)), at)
	s.addFile(5300, "收到.gif", protocol.FilePurposeSticker, protocol.SenderUser, 9, 0, 0, sampleGIF(), at)
}

// samplePNG 生成一张 w×h 的渐变 PNG。
func samplePNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 255 / w), G: uint8(y * 255 / h), B: 200, A: 255}) //nolint:gosec // 取值在 0～255
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// sampleGIF 生成一张 120×120 的两帧 GIF。
func sampleGIF() []byte {
	pal := color.Palette{color.White, color.RGBA{R: 37, G: 99, B: 235, A: 255}}
	var frames []*image.Paletted
	for i := 0; i < 2; i++ {
		img := image.NewPaletted(image.Rect(0, 0, 120, 120), pal)
		for y := 30 + i*10; y < 90-i*10; y++ {
			for x := 30 + i*10; x < 90-i*10; x++ {
				img.SetColorIndex(x, y, 1)
			}
		}
		frames = append(frames, img)
	}
	var b bytes.Buffer
	_ = gif.EncodeAll(&b, &gif.GIF{Image: frames, Delay: []int{50, 50}})
	return b.Bytes()
}

// samplePDF 生成只有一页、写着 text（只能是 ASCII）的 PDF。
func samplePDF(text string) []byte {
	content := fmt.Sprintf("BT /F1 24 Tf 72 720 Td (%s) Tj ET", text)
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// ---- 推送 ----

// connsOf 返回用户的全部在线连接。调用方持有 mu。
func (s *Server) connsOf(userID int64) []*wsConn {
	var cs []*wsConn
	for _, c := range s.conns {
		if c.userID == userID {
			cs = append(cs, c)
		}
	}
	return cs
}

// pushEvent 给这些用户的全部在线终端推 event.push，d 是带 kind 的事件结构。调用方持有 mu。
func (s *Server) pushEvent(userIDs []int64, d any) {
	f := protocol.Frame{T: protocol.FrameEventPush, D: mustJSON(d)}
	for _, id := range userIDs {
		for _, c := range s.connsOf(id) {
			c.push(f)
		}
	}
}
