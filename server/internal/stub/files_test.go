package stub

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func fileInt64(v int64) *int64 { return &v }

func fileReq(name string, data []byte, purpose string) protocol.UploadCreateRequest {
	return protocol.UploadCreateRequest{Name: name, Size: int64(len(data)), SHA256: fileSum(data), Purpose: purpose}
}

// fileResp 是带响应头的结果。
type fileResp struct {
	result
	header http.Header
}

// fileRaw 发一个请求体为二进制（或为空）的请求，headers 是额外的请求头。
func fileRaw(t *testing.T, srv *httptest.Server, method, path, token string, headers map[string]string, body []byte) fileResp {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return fileResp{result{status: resp.StatusCode, body: b}, resp.Header}
}

func fileErr(t *testing.T, r fileResp, status int, code string) protocol.Error {
	t.Helper()
	return apiErr(t, r.result, status, code)
}

func filePutChunk(t *testing.T, srv *httptest.Server, token, uploadID string, idx int, chunk []byte) fileResp {
	t.Helper()
	return fileRaw(t, srv, http.MethodPut, fmt.Sprintf("/api/v1/files/uploads/%s/chunks/%d", uploadID, idx), token,
		map[string]string{protocol.UploadChunkSHA256Header: fileSum(chunk), "Content-Type": "application/octet-stream"}, chunk)
}

// fileUploadAll 创建上传、传完全部分块并完成，返回文件信息。
func fileUploadAll(t *testing.T, srv *httptest.Server, token string, req protocol.UploadCreateRequest, data []byte) protocol.FileInfo {
	t.Helper()
	r := call(t, srv, http.MethodPost, "/api/v1/files/uploads", token, "", req)
	up := decode[protocol.UploadSession](t, r.body)
	if r.status != http.StatusCreated || up.Status != protocol.UploadStatusUploading {
		t.Fatalf("create upload: %d %s", r.status, r.body)
	}
	cs := int(up.ChunkSize)
	for i := range up.ChunkCount {
		if r := filePutChunk(t, srv, token, up.UploadID, i, data[i*cs:min((i+1)*cs, len(data))]); r.status != http.StatusOK {
			t.Fatalf("chunk %d: %d %s", i, r.status, r.body)
		}
	}
	r = call(t, srv, http.MethodPost, "/api/v1/files/uploads/"+up.UploadID+"/complete", token, "", nil)
	done := decode[protocol.UploadSession](t, r.body)
	if r.status != http.StatusOK || done.File == nil {
		t.Fatalf("complete: %d %s", r.status, r.body)
	}
	return *done.File
}

func TestFilePolicy(t *testing.T) {
	_, srv := newTestServer(t)
	token := login(t, srv, "IT0021", protocol.PlatformWeb).AccessToken
	r := call(t, srv, http.MethodGet, "/api/v1/files/policy", token, "", nil)
	p := decode[protocol.FilePolicyResponse](t, r.body)
	if r.status != http.StatusOK || p.MaxFileSize != 4294967296 || p.TypeRule != protocol.FileTypeRuleBlacklist ||
		p.ChunkSize != 8388608 || p.UploadParallel != 3 || !strings.Contains(string(r.body), `"extensions":[]`) {
		t.Fatalf("policy = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/files/policy", "", "", nil), http.StatusUnauthorized, protocol.CodeUnauthorized)
}

func TestFileChunkedUploadAndDownload(t *testing.T) {
	s, srv := newTestServer(t, func(s *Server) { s.fileSt().chunkSize = 4 })
	wq := login(t, srv, "IT0021", protocol.PlatformWeb).AccessToken
	data := []byte("hello world!") // 12 字节，分 3 块
	req := fileReq("问候.txt", data, protocol.FilePurposeChat)
	req.ConvID = 2048
	r := call(t, srv, http.MethodPost, "/api/v1/files/uploads", wq, "", req)
	up := decode[protocol.UploadSession](t, r.body)
	if r.status != http.StatusCreated || up.Status != protocol.UploadStatusUploading || up.ChunkCount != 3 || up.Received != "AA==" ||
		!strings.HasPrefix(up.UploadID, "up_") || !up.ExpiresAt.Equal(up.CreatedAt.Add(7*24*time.Hour)) {
		t.Fatalf("create = %d %s", r.status, r.body)
	}
	base := "/api/v1/files/uploads/" + up.UploadID

	// 块可以任意顺序上传；缺块时不能完成。
	for _, i := range []int{2, 0} {
		if r := filePutChunk(t, srv, wq, up.UploadID, i, data[i*4:min(i*4+4, 12)]); r.status != http.StatusOK {
			t.Fatalf("chunk %d: %d %s", i, r.status, r.body)
		}
	}
	e := apiErr(t, call(t, srv, http.MethodPost, base+"/complete", wq, "", nil), http.StatusConflict, protocol.CodeFileUploadIncomplete)
	if e.Details["missing_count"] != float64(1) {
		t.Fatalf("details = %v", e.Details)
	}
	got := decode[protocol.UploadSession](t, call(t, srv, http.MethodGet, base, wq, "", nil).body)
	if got.Received != "oA==" || got.ReceivedCount != 2 { // 第 0、2 块 → 0b10100000
		t.Fatalf("resume = %+v", got)
	}
	// 相同参数再创建一次：取回原会话，文件名改为本次的值。
	req.Name = "问候2.txt"
	r = call(t, srv, http.MethodPost, "/api/v1/files/uploads", wq, "", req)
	if again := decode[protocol.UploadSession](t, r.body); r.status != http.StatusOK || again.UploadID != up.UploadID || again.Name != "问候2.txt" {
		t.Fatalf("reuse = %d %s", r.status, r.body)
	}

	chunkPath := base + "/chunks/1"
	bad := map[string]string{protocol.UploadChunkSHA256Header: fileSum([]byte("xxxx"))}
	fileErr(t, fileRaw(t, srv, http.MethodPut, chunkPath, wq, bad, data[4:8]), http.StatusBadRequest, protocol.CodeFileChunkHashMismatch)
	fileErr(t, fileRaw(t, srv, http.MethodPut, chunkPath, wq, nil, data[4:8]), http.StatusBadRequest, protocol.CodeInvalidRequest)
	fileErr(t, filePutChunk(t, srv, wq, up.UploadID, 1, []byte("o w")), http.StatusBadRequest, protocol.CodeInvalidRequest)
	fileErr(t, filePutChunk(t, srv, wq, up.UploadID, 3, []byte("abcd")), http.StatusBadRequest, protocol.CodeInvalidRequest)
	fileErr(t, filePutChunk(t, srv, wq, up.UploadID, 1, []byte("o wo!")), http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge)
	if r := filePutChunk(t, srv, wq, up.UploadID, 1, data[4:8]); r.status != http.StatusOK {
		t.Fatalf("chunk 1: %d %s", r.status, r.body)
	}

	r = call(t, srv, http.MethodPost, base+"/complete", wq, "", nil)
	done := decode[protocol.UploadSession](t, r.body)
	f := done.File
	if r.status != http.StatusOK || done.Status != protocol.UploadStatusCompleted || f == nil || f.Name != "问候2.txt" || f.Size != 12 ||
		f.SHA256 != fileSum(data) || f.Purpose != protocol.FilePurposeChat || f.ConvID != 2048 || f.UploaderID != 9 ||
		f.Preview.Kind != protocol.FilePreviewKindText || f.ThumbStatus != protocol.FileThumbNone {
		t.Fatalf("complete = %d %s", r.status, r.body)
	}
	if again := decode[protocol.UploadSession](t, call(t, srv, http.MethodPost, base+"/complete", wq, "", nil).body); again.File == nil || again.File.ID != f.ID {
		t.Fatalf("complete again = %+v", again)
	}
	fileErr(t, filePutChunk(t, srv, wq, up.UploadID, 0, data[:4]), http.StatusConflict, protocol.CodeConflict)
	apiErr(t, call(t, srv, http.MethodDelete, base, wq, "", nil), http.StatusConflict, protocol.CodeConflict)

	// 下载：整个文件、单段 Range、最后 n 字节、超出范围、多段（忽略 Range）。
	dl := fmt.Sprintf("/api/v1/files/%d/download", f.ID)
	dr := fileRaw(t, srv, http.MethodGet, dl, wq, nil, nil)
	if dr.status != http.StatusOK || string(dr.body) != string(data) || dr.header.Get("X-Content-Type-Options") != "nosniff" ||
		dr.header.Get("ETag") != `"`+f.SHA256+`"` || dr.header.Get("Accept-Ranges") != "bytes" || dr.header.Get("Cache-Control") != "no-store" ||
		dr.header.Get("Content-Disposition") != `attachment; filename="__2.txt"; filename*=UTF-8''%E9%97%AE%E5%80%992.txt` {
		t.Fatalf("download = %d %q %v", dr.status, dr.body, dr.header)
	}
	for rng, want := range map[string]string{"bytes=2-5": "llo ", "bytes=-3": "ld!", "bytes=10-": "d!"} {
		dr = fileRaw(t, srv, http.MethodGet, dl, wq, map[string]string{"Range": rng}, nil)
		if dr.status != http.StatusPartialContent || string(dr.body) != want || !strings.HasSuffix(dr.header.Get("Content-Range"), "/12") {
			t.Fatalf("range %s = %d %q %v", rng, dr.status, dr.body, dr.header)
		}
	}
	dr = fileRaw(t, srv, http.MethodGet, dl, wq, map[string]string{"Range": "bytes=20-"}, nil)
	if fileErr(t, dr, http.StatusRequestedRangeNotSatisfiable, protocol.CodeFileRangeNotSatisfiable); dr.header.Get("Content-Range") != "bytes */12" {
		t.Fatalf("416 header = %v", dr.header)
	}
	if dr = fileRaw(t, srv, http.MethodGet, dl, wq, map[string]string{"Range": "bytes=0-1,4-5"}, nil); dr.status != http.StatusOK || len(dr.body) != 12 {
		t.Fatalf("multi range = %d %q", dr.status, dr.body)
	}

	// 还没发出去：只有上传人能访问。发 file 消息后会话成员能访问，非成员仍不能。
	info := fmt.Sprintf("/api/v1/files/%d", f.ID)
	zw := login(t, srv, "IT0012", protocol.PlatformWeb).AccessToken
	ln := login(t, srv, "IT0002", protocol.PlatformWeb).AccessToken
	apiErr(t, call(t, srv, http.MethodGet, info, zw, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	c := connect(t, srv, "IT0021", protocol.PlatformWindows)
	ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, protocol.MsgSendRequest{ID: msgID(900), ConvID: 2048,
		Kind: protocol.MsgKindFile, Content: mustJSON(protocol.FileContent{File: protocol.FileRef{ID: f.ID}})}))
	if r := call(t, srv, http.MethodGet, info, zw, "", nil); r.status != http.StatusOK {
		t.Fatalf("member after send: %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodGet, info, ln, "", nil), http.StatusNotFound, protocol.CodeNotFound)

	// 所在消息撤回后：原本有权访问的人得到 file_gone，其他人仍是 not_found（接口桩没有 msg.recall，直接改数据）。
	s.mu.Lock()
	ref := s.msgByID[msgID(900)]
	m := &s.convs[2048].msgs[ref.seq-1]
	m.Recalled, m.Content = &protocol.MsgRecalled{By: 9, At: time.Now().UTC()}, nil
	s.mu.Unlock()
	e = apiErr(t, call(t, srv, http.MethodGet, info, zw, "", nil), http.StatusGone, protocol.CodeFileGone)
	if e.Details["reason"] != protocol.FileGoneRecalled {
		t.Fatalf("details = %v", e.Details)
	}
	apiErr(t, call(t, srv, http.MethodGet, info, ln, "", nil), http.StatusNotFound, protocol.CodeNotFound)
}

func TestFileInstantUpload(t *testing.T) {
	s, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWeb).AccessToken
	s.mu.Lock()
	data := s.files[5203].data
	s.mu.Unlock()
	create := func(convID int64) protocol.UploadSession {
		req := fileReq("巡检记录副本.txt", data, protocol.FilePurposeChat)
		req.ConvID = convID
		r := call(t, srv, http.MethodPost, "/api/v1/files/uploads", wq, "", req)
		up := decode[protocol.UploadSession](t, r.body)
		if r.status != http.StatusCreated || up.Status != protocol.UploadStatusChallenge || up.Challenge == nil ||
			up.Challenge.Length != int64(len(data)) || up.Challenge.Offset != 0 {
			t.Fatalf("create = %d %s", r.status, r.body)
		}
		return up
	}
	proof := func(up protocol.UploadSession, answer string) result {
		return call(t, srv, http.MethodPost, "/api/v1/files/uploads/"+up.UploadID+"/proof", wq, "", protocol.UploadProofRequest{SHA256: answer})
	}

	// 答错：挑战作废，转为分块上传，不能再应答。
	up := create(1024)
	apiErr(t, proof(up, strings.Repeat("0", 64)), http.StatusBadRequest, protocol.CodeFileUploadProofFailed)
	got := decode[protocol.UploadSession](t, call(t, srv, http.MethodGet, "/api/v1/files/uploads/"+up.UploadID, wq, "", nil).body)
	if got.Status != protocol.UploadStatusUploading || got.Challenge != nil {
		t.Fatalf("after wrong proof = %+v", got)
	}
	apiErr(t, proof(up, strings.Repeat("0", 64)), http.StatusConflict, protocol.CodeConflict)

	// 答对：直接完成，新文件记录，内容相同。
	up = create(2048)
	nonce, _ := base64.StdEncoding.DecodeString(up.Challenge.Nonce)
	h := sha256.New()
	h.Write(nonce)
	h.Write(data[up.Challenge.Offset : up.Challenge.Offset+up.Challenge.Length])
	apiErr(t, proof(up, "XYZ"), http.StatusBadRequest, protocol.CodeInvalidRequest)
	r := proof(up, hex.EncodeToString(h.Sum(nil)))
	done := decode[protocol.UploadSession](t, r.body)
	if r.status != http.StatusOK || done.Status != protocol.UploadStatusCompleted || done.File == nil || done.File.ID == 5203 ||
		done.File.ConvID != 2048 || done.File.SHA256 != fileSum(data) {
		t.Fatalf("proof = %d %s", r.status, r.body)
	}
	if r := fileRaw(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/files/%d/download", done.File.ID), wq, nil, nil); !bytes.Equal(r.body, data) {
		t.Fatalf("download = %d %q", r.status, r.body)
	}
}

func TestFileUploadErrors(t *testing.T) {
	s, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWeb).AccessToken
	zw := login(t, srv, "IT0012", protocol.PlatformWeb).AccessToken
	wh := login(t, srv, "IT0019", protocol.PlatformWeb).AccessToken
	data := []byte("abc")
	mk := func(name, purpose string, edit func(*protocol.UploadCreateRequest)) protocol.UploadCreateRequest {
		req := fileReq(name, data, purpose)
		switch purpose {
		case protocol.FilePurposeChat:
			req.ConvID = 2048
		case protocol.FilePurposeSpace:
			req.SpaceID = 3
		}
		if edit != nil {
			edit(&req)
		}
		return req
	}
	parent := func(id int64) func(*protocol.UploadCreateRequest) {
		return func(r *protocol.UploadCreateRequest) { r.SpaceID, r.ParentID = 52, &id }
	}
	for _, tc := range []struct {
		name   string
		token  string
		req    protocol.UploadCreateRequest
		status int
		code   string
	}{
		{"文件名含 /", wq, mk("a/b.txt", protocol.FilePurposeChat, nil), 400, protocol.CodeInvalidRequest},
		{"文件名含改变文字方向的字符", wq, mk("a\u202eb.txt", protocol.FilePurposeChat, nil), 400, protocol.CodeInvalidRequest},
		{"空文件", wq, mk("a.txt", protocol.FilePurposeChat, func(r *protocol.UploadCreateRequest) { r.Size = 0 }), 400, protocol.CodeInvalidRequest},
		{"sha256 不是小写十六进制", wq, mk("a.txt", protocol.FilePurposeChat, func(r *protocol.UploadCreateRequest) { r.SHA256 = strings.ToUpper(r.SHA256) }), 400, protocol.CodeInvalidRequest},
		{"头像不经本接口", wq, mk("a.png", protocol.FilePurposeAvatar, nil), 400, protocol.CodeInvalidRequest},
		{"开放接口的用途", wq, mk("a.txt", protocol.FilePurposeOpen, nil), 400, protocol.CodeInvalidRequest},
		{"chat 缺 conv_id", wq, mk("a.txt", protocol.FilePurposeChat, func(r *protocol.UploadCreateRequest) { r.ConvID = 0 }), 400, protocol.CodeInvalidRequest},
		{"超过 4 GB", wq, mk("a.txt", protocol.FilePurposeChat, func(r *protocol.UploadCreateRequest) { r.Size = 5 << 30 }), 413, protocol.CodeFileTooLarge},
		{"不是会话成员", wq, mk("a.txt", protocol.FilePurposeChat, func(r *protocol.UploadCreateRequest) { r.ConvID = 2050 }), 403, protocol.CodeNotMember},
		{"会话不存在", wq, mk("a.txt", protocol.FilePurposeChat, func(r *protocol.UploadCreateRequest) { r.ConvID = 9999 }), 404, protocol.CodeNotFound},
		{"普通用户传公告附件", zw, mk("a.txt", protocol.FilePurposeNotice, nil), 403, protocol.CodeForbidden},
		{"表情不是图片", wq, mk("a.bmp", protocol.FilePurposeSticker, nil), 400, protocol.CodeFileTypeNotAllowed},
		{"表情超过 1 MB", wq, mk("a.png", protocol.FilePurposeSticker, func(r *protocol.UploadCreateRequest) { r.Size = 2 << 20 }), 413, protocol.CodeFileTooLarge},
		{"只读成员传到部门空间", wh, mk("a.txt", protocol.FilePurposeSpace, nil), 403, protocol.CodeSpaceReadOnly},
		{"空间不存在", wq, mk("a.txt", protocol.FilePurposeSpace, func(r *protocol.UploadCreateRequest) { r.SpaceID = 9999 }), 404, protocol.CodeNotFound},
		{"目标是文件不是目录", wq, mk("a.txt", protocol.FilePurposeSpace, func(r *protocol.UploadCreateRequest) { r.ParentID = fileInt64(902) }), 404, protocol.CodeNotFound},
		{"被共享的人传到根目录", wq, mk("a.txt", protocol.FilePurposeSpace, parent(0)), 404, protocol.CodeNotFound},
	} {
		if r := call(t, srv, http.MethodPost, "/api/v1/files/uploads", tc.token, "", tc.req); r.status != tc.status ||
			decode[protocol.ErrorBody](t, r.body).Err.Code != tc.code {
			t.Errorf("%s: got %d %s, want %d %s", tc.name, r.status, r.body, tc.status, tc.code)
		}
	}
	// 被共享了 edit 的人可以传到共享的文件夹里。
	if r := call(t, srv, http.MethodPost, "/api/v1/files/uploads", wq, "", mk("a.txt", protocol.FilePurposeSpace, parent(1203))); r.status != http.StatusCreated {
		t.Fatalf("upload into shared folder: %d %s", r.status, r.body)
	}

	// 白名单：没有扩展名的、不在名单里的拒绝；黑名单不区分大小写。
	s.mu.Lock()
	st := s.fileSt()
	st.typeRule, st.extensions = protocol.FileTypeRuleWhitelist, []string{"png"}
	s.mu.Unlock()
	for _, name := range []string{"a.txt", "README"} {
		e := apiErr(t, call(t, srv, http.MethodPost, "/api/v1/files/uploads", wq, "", mk(name, protocol.FilePurposeChat, nil)),
			http.StatusBadRequest, protocol.CodeFileTypeNotAllowed)
		if e.Details["type_rule"] != protocol.FileTypeRuleWhitelist {
			t.Fatalf("%s: details = %v", name, e.Details)
		}
	}
	s.mu.Lock()
	st.typeRule, st.extensions = protocol.FileTypeRuleBlacklist, []string{"exe"}
	s.spaceSt().spaces[40].quota = 10
	s.mu.Unlock()
	e := apiErr(t, call(t, srv, http.MethodPost, "/api/v1/files/uploads", wq, "", mk("setup.EXE", protocol.FilePurposeChat, nil)),
		http.StatusBadRequest, protocol.CodeFileTypeNotAllowed)
	if e.Details["ext"] != "exe" {
		t.Fatalf("details = %v", e.Details)
	}
	e = apiErr(t, call(t, srv, http.MethodPost, "/api/v1/files/uploads", wq, "", mk("a.txt", protocol.FilePurposeSpace,
		func(r *protocol.UploadCreateRequest) { r.SpaceID = 40 })), http.StatusConflict, protocol.CodeSpaceQuotaExceeded)
	if e.Details["quota_bytes"] != float64(10) {
		t.Fatalf("details = %v", e.Details)
	}

	// 别人的会话、过期的会话、整文件校验不符、取消。
	r := call(t, srv, http.MethodPost, "/api/v1/files/uploads", wq, "", mk("a.txt", protocol.FilePurposeChat, nil))
	up := decode[protocol.UploadSession](t, r.body)
	base := "/api/v1/files/uploads/" + up.UploadID
	apiErr(t, call(t, srv, http.MethodGet, base, zw, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	if r := filePutChunk(t, srv, wq, up.UploadID, 0, []byte("abd")); r.status != http.StatusOK {
		t.Fatalf("chunk: %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodPost, base+"/complete", wq, "", nil), http.StatusUnprocessableEntity, protocol.CodeFileHashMismatch)
	apiErr(t, call(t, srv, http.MethodGet, base, wq, "", nil), http.StatusNotFound, protocol.CodeNotFound)

	r = call(t, srv, http.MethodPost, "/api/v1/files/uploads", wq, "", mk("b.txt", protocol.FilePurposeChat, nil))
	up = decode[protocol.UploadSession](t, r.body)
	s.mu.Lock()
	s.fileSt().uploads[up.UploadID].expiresAt = time.Now().Add(-time.Minute)
	s.mu.Unlock()
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/files/uploads/"+up.UploadID, wq, "", nil), http.StatusGone, protocol.CodeFileUploadExpired)

	r = call(t, srv, http.MethodPost, "/api/v1/files/uploads", wq, "", mk("c.txt", protocol.FilePurposeNotice, nil))
	up = decode[protocol.UploadSession](t, r.body)
	for range 2 { // 不存在的会话也返回 204
		if r := call(t, srv, http.MethodDelete, "/api/v1/files/uploads/"+up.UploadID, wq, "", nil); r.status != http.StatusNoContent {
			t.Fatalf("cancel = %d %s", r.status, r.body)
		}
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/files/uploads/"+up.UploadID, wq, "", nil), http.StatusNotFound, protocol.CodeNotFound)
}

func TestFileAccessPreviewThumbnail(t *testing.T) {
	_, srv := newTestServer(t, fileUnboundNotice)
	wq := login(t, srv, "IT0021", protocol.PlatformWeb).AccessToken
	ln := login(t, srv, "IT0002", protocol.PlatformWeb).AccessToken
	zw := login(t, srv, "IT0012", protocol.PlatformWeb).AccessToken
	zm := login(t, srv, "BG0041", protocol.PlatformWeb).AccessToken
	get := func(path, token string) fileResp { return fileRaw(t, srv, http.MethodGet, path, token, nil, nil) }

	// 示例聊天文件 5202（会话 2048）：成员能访问，非成员不能。
	info := decode[protocol.FileInfo](t, get("/api/v1/files/5202", wq).body)
	if info.Name != "机房照片.png" || info.ThumbStatus != protocol.FileThumbReady || info.Preview.Kind != protocol.FilePreviewKindImage {
		t.Fatalf("info = %+v", info)
	}
	fileErr(t, get("/api/v1/files/5202", ln), http.StatusNotFound, protocol.CodeNotFound)

	// 缩略图：640×480 缩成 400×300；GIF 小图不放大；不是图片返回 preview_unavailable。
	for path, size := range map[string][2]int{"/api/v1/files/5202/thumbnail": {400, 300}, "/api/v1/files/5300/thumbnail": {120, 120}} {
		r := get(path, wq)
		img, err := jpeg.Decode(bytes.NewReader(r.body))
		if r.status != http.StatusOK || r.header.Get("Content-Type") != "image/jpeg" || err != nil ||
			img.Bounds().Dx() != size[0] || img.Bounds().Dy() != size[1] {
			t.Fatalf("%s = %d %v %v", path, r.status, r.header, err)
		}
	}
	e := fileErr(t, get("/api/v1/files/5203/thumbnail", wq), http.StatusConflict, protocol.CodeFilePreviewUnavailable)
	if e.Details["reason"] != protocol.FilePreviewReasonTypeUnsupported {
		t.Fatalf("details = %v", e.Details)
	}

	// 预览：文本前 1 MB、Office 转成 PDF、PDF 原文件、压缩包不支持。
	r := get("/api/v1/files/5203/preview/content", wq)
	if r.status != http.StatusOK || r.header.Get("Content-Type") != "text/plain; charset=utf-8" || !strings.Contains(string(r.body), "巡检") ||
		!strings.HasPrefix(r.header.Get("Content-Disposition"), "attachment;") {
		t.Fatalf("text preview = %d %v %q", r.status, r.header, r.body)
	}
	pv := decode[protocol.FilePreview](t, get("/api/v1/files/5200/preview", wq).body)
	if pv.Kind != protocol.FilePreviewKindOffice || pv.Status != protocol.FilePreviewStatusReady || pv.ContentType != "application/pdf" {
		t.Fatalf("office preview = %+v", pv)
	}
	for _, id := range []int{5200, 5201} {
		r = get(fmt.Sprintf("/api/v1/files/%d/preview/content", id), zw)
		if r.status != http.StatusOK || r.header.Get("Content-Type") != "application/pdf" || !bytes.HasPrefix(r.body, []byte("%PDF-")) {
			t.Fatalf("%d preview content = %d %v", id, r.status, r.header)
		}
	}
	if r = fileRaw(t, srv, http.MethodGet, "/api/v1/files/5201/preview/content", zw, map[string]string{"Range": "bytes=0-7"}, nil); r.status != http.StatusPartialContent || string(r.body) != "%PDF-1.4" {
		t.Fatalf("pdf range = %d %q", r.status, r.body)
	}
	pv = decode[protocol.FilePreview](t, get("/api/v1/files/5204/preview", wq).body)
	if pv.Kind != protocol.FilePreviewKindNone || pv.Status != protocol.FilePreviewStatusUnsupported || pv.Reason != protocol.FilePreviewReasonTypeUnsupported {
		t.Fatalf("zip preview = %+v", pv)
	}
	fileErr(t, get("/api/v1/files/5204/preview/content", wq), http.StatusConflict, protocol.CodeFilePreviewUnavailable)

	// 没随公告发布的附件只有上传人能访问；收藏的表情只有收藏它的人能访问。
	fileErr(t, get("/api/v1/files/5122", wq), http.StatusNotFound, protocol.CodeNotFound)
	fileErr(t, get("/api/v1/files/5300", zw), http.StatusNotFound, protocol.CodeNotFound)
	for path, token := range map[string]string{"/api/v1/files/5122": zm, "/api/v1/files/5300": wq} {
		if r := get(path, token); r.status != http.StatusOK {
			t.Fatalf("%s = %d %s", path, r.status, r.body)
		}
	}

	// 文件库文件按空间权限：部门成员、历史版本、共享的文件夹；回收站里的谁都不能访问。
	for path, token := range map[string]string{"/api/v1/files/6001": zw, "/api/v1/files/6004": zw, "/api/v1/files/6040": wq, "/api/v1/files/6032": zw} {
		if r := get(path, token); r.status != http.StatusOK {
			t.Fatalf("%s = %d %s", path, r.status, r.body)
		}
	}
	fileErr(t, get("/api/v1/files/6001", zm), http.StatusNotFound, protocol.CodeNotFound)
	fileErr(t, get("/api/v1/files/6040", zw), http.StatusNotFound, protocol.CodeNotFound)
	fileErr(t, get("/api/v1/files/6011", ln), http.StatusNotFound, protocol.CodeNotFound)
	fileErr(t, get("/api/v1/files/abc", wq), http.StatusNotFound, protocol.CodeNotFound)
}

func TestFileDownloadTicket(t *testing.T) {
	_, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWeb).AccessToken
	ticket := func(id int) protocol.FileDownloadTicketResponse {
		r := call(t, srv, http.MethodPost, fmt.Sprintf("/api/v1/files/%d/download-ticket", id), wq, "", nil)
		tk := decode[protocol.FileDownloadTicketResponse](t, r.body)
		if r.status != http.StatusOK || !strings.HasPrefix(tk.Ticket, "dt_") || tk.URL != fmt.Sprintf("/api/v1/files/%d/download?ticket=%s", id, tk.Ticket) {
			t.Fatalf("ticket = %d %s", r.status, r.body)
		}
		return tk
	}
	tk := ticket(5202)
	r := fileRaw(t, srv, http.MethodGet, tk.URL, "", nil, nil)
	if r.status != http.StatusOK || len(r.body) == 0 || r.header.Get("Content-Type") != "application/octet-stream" ||
		!strings.Contains(r.header.Get("Content-Disposition"), `filename="____.png"`) {
		t.Fatalf("download with ticket = %d %v", r.status, r.header)
	}
	fileErr(t, fileRaw(t, srv, http.MethodGet, tk.URL, "", nil, nil), http.StatusForbidden, protocol.CodeFileDownloadTicketInvalid)
	tk = ticket(5202)
	fileErr(t, fileRaw(t, srv, http.MethodGet, "/api/v1/files/5203/download?ticket="+tk.Ticket, "", nil, nil),
		http.StatusForbidden, protocol.CodeFileDownloadTicketInvalid)
	fileErr(t, fileRaw(t, srv, http.MethodGet, "/api/v1/files/5202/download", "", nil, nil), http.StatusUnauthorized, protocol.CodeUnauthorized)

	tk = ticket(5202)
	call(t, srv, http.MethodPost, "/api/v1/auth/logout", wq, "", nil)
	fileErr(t, fileRaw(t, srv, http.MethodGet, tk.URL, "", nil, nil), http.StatusForbidden, protocol.CodeFileDownloadTicketInvalid)

	ln := login(t, srv, "IT0002", protocol.PlatformWeb).AccessToken
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/files/5202/download-ticket", ln, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	ly := login(t, srv, "IT0031", protocol.PlatformWeb).AccessToken // 必须先改密
	fileErr(t, fileRaw(t, srv, http.MethodGet, "/api/v1/files/5200/download", ly, nil, nil), http.StatusForbidden, protocol.CodePasswordChangeRequired)
}

func TestFileNoticeHook(t *testing.T) {
	_, srv := newTestServer(t, fileUnboundNotice)
	wq := login(t, srv, "IT0021", protocol.PlatformWeb).AccessToken
	zm := login(t, srv, "BG0041", protocol.PlatformWeb).AccessToken
	old := fileNoticeAccess
	t.Cleanup(func() { fileNoticeAccess = old })
	// 已绑定到公告：按公告模块的结果，上传人也不例外。
	fileNoticeAccess = func(_ *Server, userID, fileID int64) (bool, bool) { return fileID == 5121, userID == 9 }
	if r := call(t, srv, http.MethodGet, "/api/v1/files/5121", wq, "", nil); r.status != http.StatusOK {
		t.Fatalf("bound, allowed = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/files/5121", zm, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	// 没绑定：只有上传人。
	fileNoticeAccess = old
	if r := call(t, srv, http.MethodGet, "/api/v1/files/5122", zm, "", nil); r.status != http.StatusOK {
		t.Fatalf("unbound, uploader = %d %s", r.status, r.body)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/files/5122", wq, "", nil), http.StatusNotFound, protocol.CodeNotFound)
}

// fileUnboundNotice 加一个周敏上传、还没存进草稿也没随公告发布的公告附件 5122（5121 已随公告 88 发给全员）。
func fileUnboundNotice(s *Server) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addFile(5122, "未发布的附件.docx", protocol.FilePurposeNotice, protocol.SenderUser, 41, 0, 0, []byte("draft attachment"), s.now())
}
