package stub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

// convDo 以 token 调一个会话接口。
func convDo(t *testing.T, srv *httptest.Server, token, method, path string, body any) result {
	t.Helper()
	return call(t, srv, method, "/api/v1/convs"+path, token, "", body)
}

// convOK 检查 HTTP 状态并解码响应体。
func convOK[T any](t *testing.T, r result, status int) T {
	t.Helper()
	if r.status != status {
		t.Fatalf("status = %d, want %d: %s", r.status, status, r.body)
	}
	return decode[T](t, r.body)
}

// convNoContent 要求响应 204。
func convNoContent(t *testing.T, r result) {
	t.Helper()
	if r.status != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", r.status, r.body)
	}
}

// convLast 取会话里本人能看到的最后 n 条消息。
func convLast(t *testing.T, srv *httptest.Server, token string, convID int64, n int) []protocol.Message {
	t.Helper()
	r := convDo(t, srv, token, http.MethodGet, fmt.Sprintf("/%d/messages?limit=%d", convID, n), nil)
	return convOK[protocol.ConvHistoryResponse](t, r, http.StatusOK).Items
}

func convSys(t *testing.T, m protocol.Message) protocol.SystemContent {
	t.Helper()
	if m.Kind != protocol.MsgKindSystem || m.SenderKind != protocol.SenderSystem {
		t.Fatalf("not a system message: %+v", m)
	}
	return decode[protocol.SystemContent](t, m.Content)
}

// convSeedID 是示例消息的 ID。
func convSeedID(convID, seq int64) string {
	return fmt.Sprintf("0193f2c4-%04x-7000-8000-%012x", convID, seq)
}

// convDetails 把错误的 details 序列化成 JSON，方便按子串检查。
func convDetails(e protocol.Error) string { return string(mustJSON(e.Details)) }

func TestConvAppConv(t *testing.T) {
	s, srv := newTestServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	c := authed(t, srv, l)
	s.mu.Lock()
	notice := s.convAppConv(9, convNoticeAppID)
	same := s.convAppConv(9, convNoticeAppID)
	ai := s.convAppConv(9, convAIAppID)
	msg := s.newMsg(notice, convNoticeAppID, protocol.MsgKindText, mustJSON(protocol.TextContent{Text: "元旦放假安排已发布"}))
	msg.SenderKind = protocol.SenderApp
	s.appendMsg(notice, msg, nil, nil)
	s.mu.Unlock()
	if same != notice || ai == notice || notice.members[9] == nil || len(notice.members) != 1 {
		t.Fatalf("app convs: notice %d, same %d, ai %d", notice.id, same.id, ai.id)
	}
	if f := c.read(); f.T != protocol.FrameMsgPush {
		t.Fatalf("push = %+v", f)
	}

	v := convOK[protocol.Conv](t, convDo(t, srv, l.AccessToken, http.MethodGet, fmt.Sprintf("/%d", notice.id), nil), http.StatusOK)
	if v.Type != protocol.ConvTypeApp || v.PeerAppID != convNoticeAppID || v.MemberCount != 1 || v.ReadonlyReason != protocol.ConvReadonlyAppNotice || v.Unread != 1 {
		t.Fatalf("notice conv = %+v", v)
	}
	if v := convOK[protocol.Conv](t, convDo(t, srv, l.AccessToken, http.MethodGet, fmt.Sprintf("/%d", ai.id), nil), http.StatusOK); v.ReadonlyReason != "" {
		t.Fatalf("ai conv = %+v", v)
	}
	if f := c.request(protocol.FrameMsgSend, textReq(notice.id, 1, protocol.TextContent{Text: "收到"})); errCode(f) != protocol.CodeForbidden {
		t.Fatalf("reply to app: %+v", f)
	}
	ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, textReq(ai.id, 2, protocol.TextContent{Text: "差旅住宿怎么报销"})))
	img := protocol.MsgSendRequest{ID: msgID(3), ConvID: ai.id, Kind: protocol.MsgKindImage,
		Content: mustJSON(protocol.ImageContent{File: protocol.FileRef{ID: 5300}, Width: 1, Height: 1})}
	if f := c.request(protocol.FrameMsgSend, img); errCode(f) != protocol.CodeInvalidRequest {
		t.Fatalf("image to ai: %+v", f)
	}

	// 应用会话能转发出去，不能作为转发目标；聊天记录的标题和姓名用应用名称。
	r := convDo(t, srv, l.AccessToken, http.MethodPost, fmt.Sprintf("/%d/forward", notice.id), protocol.ConvForwardRequest{ID: msgID(4),
		MsgIDs: []string{msg.ID}, Mode: protocol.ConvForwardMerged, TargetConvIDs: []int64{2048, ai.id}})
	resp := convOK[protocol.ConvForwardResponse](t, r, http.StatusOK)
	if resp.Items[1].Err == nil || resp.Items[1].Err.Code != protocol.CodeForbidden {
		t.Fatalf("forward to ai = %+v", resp)
	}
	cr := decode[protocol.ChatRecordContent](t, convLast(t, srv, l.AccessToken, 2048, 1)[0].Content)
	if cr.Title != "公告助手的聊天记录" || cr.Items[0].SenderName != "公告助手" || cr.Items[0].SenderKind != protocol.SenderApp {
		t.Fatalf("chat_record = %+v", cr)
	}
	if ms := convOK[protocol.ConvMembersResponse](t, convDo(t, srv, l.AccessToken, http.MethodGet, fmt.Sprintf("/%d/members", notice.id), nil),
		http.StatusOK).Items; len(ms) != 1 || ms[0].User.ID != 9 {
		t.Fatalf("app members = %+v", ms)
	}
}

func TestConvDirectAndSelf(t *testing.T) {
	_, srv := newTestServer(t)
	tok := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken

	if c := convOK[protocol.Conv](t, convDo(t, srv, tok, http.MethodPost, "/direct", protocol.ConvDirectRequest{UserID: 17}), http.StatusOK); c.ID != 2048 {
		t.Fatalf("existing direct = %+v", c)
	}
	c := convOK[protocol.Conv](t, convDo(t, srv, tok, http.MethodPost, "/direct", protocol.ConvDirectRequest{UserID: 12}), http.StatusCreated)
	if c.Type != protocol.ConvTypeDirect || c.MaxSeq != 0 || c.PeerUser == nil || c.PeerUser.ID != 12 || c.MemberCount != 2 {
		t.Fatalf("new direct = %+v", c)
	}
	if again := convOK[protocol.Conv](t, convDo(t, srv, tok, http.MethodPost, "/direct", protocol.ConvDirectRequest{UserID: 12}), http.StatusOK); again.ID != c.ID {
		t.Fatalf("second call created another conv: %d", again.ID)
	}
	apiErr(t, convDo(t, srv, tok, http.MethodPost, "/direct", protocol.ConvDirectRequest{UserID: 9}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, tok, http.MethodPost, "/direct", struct{}{}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, tok, http.MethodPost, "/direct", protocol.ConvDirectRequest{UserID: 35}), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, convDo(t, srv, tok, http.MethodPost, "/direct", protocol.ConvDirectRequest{UserID: 99999}), http.StatusNotFound, protocol.CodeNotFound)

	self := convOK[protocol.Conv](t, convDo(t, srv, tok, http.MethodPost, "/self", nil), http.StatusCreated)
	if self.Type != protocol.ConvTypeSelf || self.MemberCount != 1 {
		t.Fatalf("self = %+v", self)
	}
	if again := convOK[protocol.Conv](t, convDo(t, srv, tok, http.MethodPost, "/self", nil), http.StatusOK); again.ID != self.ID {
		t.Fatalf("second self = %d", again.ID)
	}
	if d := convOK[protocol.Conv](t, convDo(t, srv, tok, http.MethodGet, fmt.Sprintf("/%d", c.ID), nil), http.StatusOK); d.ID != c.ID {
		t.Fatalf("detail = %+v", d)
	}
	apiErr(t, convDo(t, srv, tok, http.MethodGet, "/2050", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, convDo(t, srv, tok, http.MethodGet, "/abc", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/convs/1024", "", "", nil), http.StatusUnauthorized, protocol.CodeUnauthorized)
}

func TestConvCreateGroup(t *testing.T) {
	_, srv := newTestServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	a := authed(t, srv, l)
	b := connect(t, srv, "IT0012", protocol.PlatformAndroid)

	r := convDo(t, srv, l.AccessToken, http.MethodPost, "/groups", protocol.ConvCreateGroupRequest{UserIDs: []int64{17, 12, 17, 9}})
	c := convOK[protocol.Conv](t, r, http.StatusCreated)
	if c.Name != "王强、张伟、赵磊" || c.Role != protocol.ConvRoleOwner || c.OwnerID != 9 || c.MemberCount != 3 || c.MaxSeq != 1 {
		t.Fatalf("group = %+v", c)
	}
	for _, cl := range []*client{a, b} { // 建群人自己的终端也收到
		f := cl.read()
		m := decode[protocol.Message](t, f.D)
		if sc := convSys(t, m); f.T != protocol.FrameMsgPush || sc.Event != protocol.SysEventGroupCreated || sc.ActorID != 9 ||
			fmt.Sprint(sc.UserIDs) != "[17 12]" {
			t.Fatalf("group_created = %+v", sc)
		}
	}

	named := convOK[protocol.Conv](t, convDo(t, srv, l.AccessToken, http.MethodPost, "/groups",
		protocol.ConvCreateGroupRequest{Name: " 评审小组 ", UserIDs: []int64{21}}), http.StatusCreated)
	if named.Name != "评审小组" {
		t.Fatalf("name = %q", named.Name)
	}
	e := apiErr(t, convDo(t, srv, l.AccessToken, http.MethodPost, "/groups", protocol.ConvCreateGroupRequest{UserIDs: []int64{9}}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)
	if !strings.Contains(convDetails(e), "user_ids") {
		t.Fatalf("details = %v", e.Details)
	}
	apiErr(t, convDo(t, srv, l.AccessToken, http.MethodPost, "/groups",
		protocol.ConvCreateGroupRequest{Name: strings.Repeat("群", 31), UserIDs: []int64{17}}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	e = apiErr(t, convDo(t, srv, l.AccessToken, http.MethodPost, "/groups", protocol.ConvCreateGroupRequest{UserIDs: []int64{17, 35, 4040}}),
		http.StatusNotFound, protocol.CodeNotFound)
	if !strings.Contains(convDetails(e), "[35,4040]") {
		t.Fatalf("details = %v", e.Details)
	}
	many := make([]int64, convGroupMaxMembers)
	for i := range many {
		many[i] = int64(10000 + i)
	}
	e = apiErr(t, convDo(t, srv, l.AccessToken, http.MethodPost, "/groups", protocol.ConvCreateGroupRequest{UserIDs: many}),
		http.StatusConflict, protocol.CodeConvGroupFull)
	if !strings.Contains(convDetails(e), `"member_count":501`) {
		t.Fatalf("details = %v", e.Details)
	}
}

func TestConvUpdateGroup(t *testing.T) {
	_, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	ln := login(t, srv, "IT0002", protocol.PlatformWindows).AccessToken
	zw := login(t, srv, "IT0012", protocol.PlatformWindows).AccessToken

	name, notice, on := "项目周会（新）", "下周起改到周二", true
	c := convOK[protocol.Conv](t, convDo(t, srv, wq, http.MethodPatch, "/1101",
		protocol.ConvUpdateRequest{Name: &name, Notice: &notice, MuteAll: &on}), http.StatusOK)
	if c.Name != name || c.Notice == nil || c.Notice.Text != notice || c.Notice.UpdatedBy.ID != 9 || !c.MuteAll || c.MaxSeq != 15 {
		t.Fatalf("updated = %+v", c)
	}
	var events []string
	for _, m := range convLast(t, srv, wq, 1101, 3) {
		events = append(events, convSys(t, m).Event)
	}
	if fmt.Sprint(events) != "[group_renamed group_notice group_mute_all]" {
		t.Fatalf("events = %v", events)
	}
	// 值没变时不生成事件。
	if c = convOK[protocol.Conv](t, convDo(t, srv, wq, http.MethodPatch, "/1101", protocol.ConvUpdateRequest{Name: &name, MuteAll: &on}),
		http.StatusOK); c.MaxSeq != 15 {
		t.Fatalf("no-op update added events: max_seq %d", c.MaxSeq)
	}
	if c := convOK[protocol.Conv](t, convDo(t, srv, zw, http.MethodGet, "/1101", nil), http.StatusOK); c.ReadonlyReason != protocol.ConvReadonlyMuted {
		t.Fatalf("member view = %+v", c)
	}

	empty, long := "  ", strings.Repeat("字", protocol.ConvNoticeMaxLen+1)
	apiErr(t, convDo(t, srv, zw, http.MethodPatch, "/1101", protocol.ConvUpdateRequest{Notice: &notice}), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, convDo(t, srv, wq, http.MethodPatch, "/1101", struct{}{}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, wq, http.MethodPatch, "/1101", protocol.ConvUpdateRequest{Name: &empty}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, wq, http.MethodPatch, "/1101", protocol.ConvUpdateRequest{Notice: &long}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, wq, http.MethodPatch, "/2048", protocol.ConvUpdateRequest{Notice: &notice}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, wq, http.MethodPatch, "/2050", protocol.ConvUpdateRequest{Notice: &notice}), http.StatusNotFound, protocol.CodeNotFound)

	// 部门群：群管理员能改公告，不能改群名。
	apiErr(t, convDo(t, srv, ln, http.MethodPatch, "/1024", protocol.ConvUpdateRequest{Name: &name}), http.StatusForbidden, protocol.CodeForbidden)
	clear := ""
	if c := convOK[protocol.Conv](t, convDo(t, srv, ln, http.MethodPatch, "/1024", protocol.ConvUpdateRequest{Notice: &clear}),
		http.StatusOK); c.Notice != nil || c.MaxSeq != 357 {
		t.Fatalf("cleared notice = %+v", c)
	}
	if sc := convSys(t, convLast(t, srv, ln, 1024, 1)[0]); sc.Event != protocol.SysEventGroupNotice || sc.Text != "" || sc.ActorID != 21 {
		t.Fatalf("group_notice = %+v", sc)
	}
}

func TestConvMembersAdminsTransferLeaveDissolve(t *testing.T) {
	_, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken // 1101 群主
	ln := login(t, srv, "IT0002", protocol.PlatformWindows).AccessToken // 1101 群管理员
	zw := login(t, srv, "IT0012", protocol.PlatformWindows).AccessToken // 1101 普通成员
	zl := login(t, srv, "IT0010", protocol.PlatformWindows).AccessToken // 赵磊，不在 1101

	ms := convOK[protocol.ConvMembersResponse](t, convDo(t, srv, zw, http.MethodGet, "/1101/members", nil), http.StatusOK).Items
	if len(ms) != 3 || ms[0].User.ID != 9 || ms[0].Role != protocol.ConvRoleOwner || ms[1].User.ID != 21 || ms[2].Role != protocol.ConvRoleMember {
		t.Fatalf("members = %+v", ms)
	}
	apiErr(t, convDo(t, srv, zl, http.MethodGet, "/1101/members", nil), http.StatusNotFound, protocol.CodeNotFound)

	// 普通成员也能拉人；已在群里的跳过。
	c := convOK[protocol.Conv](t, convDo(t, srv, zw, http.MethodPost, "/1101/members", protocol.ConvAddMembersRequest{UserIDs: []int64{12, 21}}), http.StatusOK)
	if c.MemberCount != 4 || c.MaxSeq != 13 {
		t.Fatalf("after add = %+v", c)
	}
	if sc := convSys(t, convLast(t, srv, zl, 1101, 5)[0]); sc.Event != protocol.SysEventMembersAdded || fmt.Sprint(sc.UserIDs) != "[12]" {
		t.Fatalf("new member sees = %+v", sc) // 新成员只能看到加入事件起的消息
	}
	if c := convOK[protocol.Conv](t, convDo(t, srv, zl, http.MethodGet, "/1101", nil), http.StatusOK); c.JoinedSeq != 12 {
		t.Fatalf("joined_seq = %d", c.JoinedSeq)
	}
	if c := convOK[protocol.Conv](t, convDo(t, srv, zw, http.MethodPost, "/1101/members", protocol.ConvAddMembersRequest{UserIDs: []int64{12}}),
		http.StatusOK); c.MaxSeq != 13 {
		t.Fatalf("re-adding a member added an event: %d", c.MaxSeq)
	}
	apiErr(t, convDo(t, srv, zw, http.MethodPost, "/1101/members", protocol.ConvAddMembersRequest{UserIDs: []int64{35}}), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, convDo(t, srv, zw, http.MethodPost, "/1101/members", protocol.ConvAddMembersRequest{}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, ln, http.MethodPost, "/1024/members", protocol.ConvAddMembersRequest{UserIDs: []int64{12}}), http.StatusForbidden, protocol.CodeForbidden)

	// 移出与群管理员。
	apiErr(t, convDo(t, srv, zw, http.MethodDelete, "/1101/members/12", nil), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, convDo(t, srv, ln, http.MethodDelete, "/1101/members/21", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, ln, http.MethodDelete, "/1101/members/9", nil), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, convDo(t, srv, ln, http.MethodPut, "/1101/admins/17", nil), http.StatusForbidden, protocol.CodeForbidden)
	convNoContent(t, convDo(t, srv, wq, http.MethodPut, "/1101/admins/17", nil))
	convNoContent(t, convDo(t, srv, wq, http.MethodPut, "/1101/admins/17", nil)) // 已是群管理员，不生成事件
	apiErr(t, convDo(t, srv, ln, http.MethodDelete, "/1101/members/17", nil), http.StatusForbidden, protocol.CodeForbidden)
	convNoContent(t, convDo(t, srv, wq, http.MethodDelete, "/1101/admins/17", nil))
	apiErr(t, convDo(t, srv, wq, http.MethodPut, "/1101/admins/9", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, wq, http.MethodPut, "/1101/admins/31", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, ln, http.MethodPut, "/1024/admins/9", nil), http.StatusForbidden, protocol.CodeForbidden)
	convNoContent(t, convDo(t, srv, ln, http.MethodDelete, "/1101/members/17", nil))
	convNoContent(t, convDo(t, srv, ln, http.MethodDelete, "/1101/members/17", nil)) // 已不在群里
	gone := convOK[protocol.Conv](t, convDo(t, srv, zw, http.MethodGet, "/1101", nil), http.StatusOK)
	if gone.Status != protocol.ConvStatusRemoved || gone.ReadonlyReason != protocol.ConvReadonlyRemoved || gone.LeftSeq != 16 || gone.MaxSeq != 16 {
		t.Fatalf("removed member view = %+v", gone)
	}
	apiErr(t, convDo(t, srv, zw, http.MethodGet, "/1101/members", nil), http.StatusForbidden, protocol.CodeNotMember)
	if last := convLast(t, srv, zw, 1101, 1)[0]; last.Seq != 16 || convSys(t, last).Event != protocol.SysEventMemberRemoved {
		t.Fatalf("removed member's last msg = %+v", last)
	}
	was, renamed := gone.Name, "改过的群名"
	if c := convOK[protocol.Conv](t, convDo(t, srv, wq, http.MethodPatch, "/1101", protocol.ConvUpdateRequest{Name: &renamed}), http.StatusOK); c.Name != renamed {
		t.Fatalf("renamed = %+v", c)
	}
	if gone = convOK[protocol.Conv](t, convDo(t, srv, zw, http.MethodGet, "/1101", nil), http.StatusOK); gone.Name != was || gone.OwnerID != 0 || gone.MemberCount != 0 {
		t.Fatalf("removed member view after rename = %+v", gone)
	}

	// 转让群主、退群、解散。
	apiErr(t, convDo(t, srv, wq, http.MethodPost, "/1101/transfer-owner", protocol.ConvTransferOwnerRequest{UserID: 9}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, wq, http.MethodPost, "/1101/transfer-owner", protocol.ConvTransferOwnerRequest{UserID: 17}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, ln, http.MethodPost, "/1101/transfer-owner", protocol.ConvTransferOwnerRequest{UserID: 12}), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, convDo(t, srv, wq, http.MethodPost, "/1101/leave", nil), http.StatusConflict, protocol.CodeConvOwnerMustTransfer)
	convNoContent(t, convDo(t, srv, wq, http.MethodPost, "/1101/transfer-owner", protocol.ConvTransferOwnerRequest{UserID: 21}))
	if c := convOK[protocol.Conv](t, convDo(t, srv, ln, http.MethodGet, "/1101", nil), http.StatusOK); c.OwnerID != 21 || c.Role != protocol.ConvRoleOwner {
		t.Fatalf("after transfer = %+v", c)
	}
	convNoContent(t, convDo(t, srv, wq, http.MethodPost, "/1101/leave", nil))
	if c := convOK[protocol.Conv](t, convDo(t, srv, wq, http.MethodGet, "/1101", nil), http.StatusOK); c.Status != protocol.ConvStatusLeft {
		t.Fatalf("after leave = %+v", c)
	}
	apiErr(t, convDo(t, srv, wq, http.MethodPost, "/1101/leave", nil), http.StatusForbidden, protocol.CodeNotMember)
	apiErr(t, convDo(t, srv, zl, http.MethodPost, "/1101/dissolve", nil), http.StatusForbidden, protocol.CodeForbidden)
	convNoContent(t, convDo(t, srv, ln, http.MethodPost, "/1101/dissolve", nil))
	d := convOK[protocol.Conv](t, convDo(t, srv, zl, http.MethodGet, "/1101", nil), http.StatusOK)
	if d.Status != protocol.ConvStatusDissolved || d.ReadonlyReason != protocol.ConvReadonlyDissolved || d.MemberCount != 0 {
		t.Fatalf("dissolved = %+v", d)
	}
	var events []string
	for _, m := range convLast(t, srv, zl, 1101, 10) {
		events = append(events, convSys(t, m).Event)
	}
	if fmt.Sprint(events) != "[members_added admins_added admins_removed member_removed group_renamed owner_transferred member_left group_dissolved]" {
		t.Fatalf("events = %v", events)
	}
	apiErr(t, convDo(t, srv, ln, http.MethodPost, "/1101/members", protocol.ConvAddMembersRequest{UserIDs: []int64{9}}), http.StatusForbidden, protocol.CodeNotMember)

	// 部门群和单聊。
	apiErr(t, convDo(t, srv, wq, http.MethodPost, "/1024/leave", nil), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, convDo(t, srv, ln, http.MethodPost, "/1024/dissolve", nil), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, convDo(t, srv, wq, http.MethodPost, "/2048/leave", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if ms := convOK[protocol.ConvMembersResponse](t, convDo(t, srv, wq, http.MethodGet, "/2048/members", nil), http.StatusOK).Items; len(ms) != 2 {
		t.Fatalf("direct members = %+v", ms)
	}
}

func TestConvRejoinVisibility(t *testing.T) {
	_, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	zw := login(t, srv, "IT0012", protocol.PlatformWindows).AccessToken
	g := convOK[protocol.Conv](t, convDo(t, srv, wq, http.MethodPost, "/groups", protocol.ConvCreateGroupRequest{Name: "临时群", UserIDs: []int64{17, 21}}), http.StatusCreated)
	path := fmt.Sprintf("/%d", g.ID)
	convNoContent(t, convDo(t, srv, wq, http.MethodDelete, path+"/members/17", nil))
	convOK[protocol.Conv](t, convDo(t, srv, wq, http.MethodPost, path+"/members", protocol.ConvAddMembersRequest{UserIDs: []int64{17}}), http.StatusOK)
	c := convOK[protocol.Conv](t, convDo(t, srv, zw, http.MethodGet, path, nil), http.StatusOK)
	if c.Status != protocol.ConvStatusActive || c.JoinedSeq != 2 || c.LeftSeq != 0 || c.MaxSeq != 3 {
		t.Fatalf("rejoined = %+v", c)
	}
	if items := convLast(t, srv, zw, g.ID, 50); len(items) != 1 || items[0].Seq != 3 {
		t.Fatalf("rejoined member sees %d msgs", len(items))
	}
	ms := convOK[protocol.ConvMembersResponse](t, convDo(t, srv, wq, http.MethodGet, path+"/members", nil), http.StatusOK).Items
	if len(ms) != 3 || ms[2].User.ID != 17 { // 重新入群排在最后
		t.Fatalf("members = %+v", ms)
	}
}

func TestConvSettingsHidden(t *testing.T) {
	_, srv := newTestServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	a := authed(t, srv, l)
	ln := connect(t, srv, "IT0002", protocol.PlatformWindows)
	on := true

	s := convOK[protocol.ConvSettings](t, convDo(t, srv, l.AccessToken, http.MethodPatch, "/2049/settings", protocol.ConvSettingsRequest{Hidden: &on}), http.StatusOK)
	if s.HiddenSeq != 3 || s.Pinned || s.Muted {
		t.Fatalf("settings = %+v", s)
	}
	f := a.read()
	if ev := decode[protocol.ConvSettingsEvent](t, f.D); f.T != protocol.FrameEventPush || ev.Kind != protocol.EventConvSettings ||
		ev.ConvID != 2049 || ev.HiddenSeq != 3 {
		t.Fatalf("conv_settings = %+v", f)
	}
	has := func(id int64) bool {
		for _, v := range ok[protocol.SyncConvsResponse](t, a.request(protocol.FrameSyncConvs, struct{}{})).Items {
			if v.ID == id {
				return true
			}
		}
		return false
	}
	if has(2049) {
		t.Fatal("hidden conv still listed")
	}
	ok[protocol.MsgSendResponse](t, ln.request(protocol.FrameMsgSend, textReq(2049, 1, protocol.TextContent{Text: "还在吗"})))
	if f := a.read(); f.T != protocol.FrameMsgPush {
		t.Fatalf("push = %+v", f)
	}
	if !has(2049) {
		t.Fatal("conv with a new message is still hidden")
	}

	s = convOK[protocol.ConvSettings](t, convDo(t, srv, l.AccessToken, http.MethodPatch, "/1102/settings", protocol.ConvSettingsRequest{Pinned: &on}), http.StatusOK)
	if !s.Pinned || !s.Muted || s.HiddenSeq != 0 {
		t.Fatalf("pinned = %+v", s)
	}
	apiErr(t, convDo(t, srv, l.AccessToken, http.MethodPatch, "/1102/settings", struct{}{}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, l.AccessToken, http.MethodPatch, "/2050/settings", protocol.ConvSettingsRequest{Pinned: &on}), http.StatusNotFound, protocol.CodeNotFound)
}

func TestConvHistory(t *testing.T) {
	_, srv := newTestServer(t)
	tok := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	get := func(query string) result { return convDo(t, srv, tok, http.MethodGet, "/1024/messages"+query, nil) }

	p := convOK[protocol.ConvHistoryResponse](t, get(""), http.StatusOK)
	if len(p.Items) != 50 || p.Items[0].Seq != 307 || p.Items[49].Seq != 356 || !p.HasMore {
		t.Fatalf("first page: %d items from %d, has_more %v", len(p.Items), p.Items[0].Seq, p.HasMore)
	}
	p = convOK[protocol.ConvHistoryResponse](t, get("?before_seq=307&limit=200"), http.StatusOK)
	if len(p.Items) != 200 || p.Items[0].Seq != 107 || !p.HasMore {
		t.Fatalf("second page: %d items from %d", len(p.Items), p.Items[0].Seq)
	}
	if p = convOK[protocol.ConvHistoryResponse](t, get("?before_seq=5"), http.StatusOK); len(p.Items) != 4 || p.HasMore {
		t.Fatalf("last page = %d items, has_more %v", len(p.Items), p.HasMore)
	}
	ids := strings.Join([]string{convSeedID(1024, 356), convSeedID(1024, 340), convSeedID(2048, 1), convSeedID(1024, 340)}, ",")
	ids = strings.Replace(ids, convSeedID(1024, 356), "0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60", 1)
	p = convOK[protocol.ConvHistoryResponse](t, get("?msg_ids="+ids), http.StatusOK)
	if len(p.Items) != 2 || p.Items[0].Seq != 340 || p.Items[1].Seq != 356 || p.HasMore {
		t.Fatalf("by ids = %+v", p)
	}
	for _, q := range []string{"?limit=0", "?limit=201", "?before_seq=abc", "?msg_ids=bad", "?msg_ids=" + convSeedID(1024, 1) + "&limit=5",
		"?msg_ids=" + strings.Repeat(convSeedID(1024, 1)+",", 50) + convSeedID(1024, 2)} {
		apiErr(t, get(q), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
	apiErr(t, convDo(t, srv, tok, http.MethodGet, "/2050/messages", nil), http.StatusNotFound, protocol.CodeNotFound)
}

func TestConvRemind(t *testing.T) {
	s, srv := newTestServer(t)
	wl := login(t, srv, "IT0021", protocol.PlatformWindows)
	wq := authed(t, srv, wl)
	ln := login(t, srv, "IT0002", protocol.PlatformWindows).AccessToken
	path := func(id string) string { return "/1024/messages/" + id + "/remind" }
	last := "0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60"

	r := convDo(t, srv, ln, http.MethodPost, path(last), nil)
	if v := convOK[protocol.MsgRemindResponse](t, r, http.StatusOK); fmt.Sprint(v.UserIDs) != "[9 17 31]" || v.OnlineCount != 1 {
		t.Fatalf("remind = %+v", v)
	}
	f := wq.read()
	if ev := decode[protocol.MsgRemindEvent](t, f.D); f.T != protocol.FrameEventPush || ev.Kind != protocol.EventMsgRemind || ev.MsgID != last ||
		ev.Seq != 356 || ev.Sender.ID != 21 || ev.Summary == "" {
		t.Fatalf("msg_remind = %+v", f)
	}
	r = convDo(t, srv, ln, http.MethodPost, path(last), protocol.MsgRemindRequest{UserIDs: []int64{9}})
	if e := apiErr(t, r, http.StatusTooManyRequests, protocol.CodeRateLimited); !strings.Contains(convDetails(e), "retry_after") {
		t.Fatalf("details = %v", e.Details)
	}
	apiErr(t, convDo(t, srv, wl.AccessToken, http.MethodPost, path(last), nil), http.StatusForbidden, protocol.CodeForbidden)
	apiErr(t, convDo(t, srv, ln, http.MethodPost, path(convSeedID(1024, 351)), nil), http.StatusBadRequest, protocol.CodeInvalidRequest) // 已撤回
	apiErr(t, convDo(t, srv, ln, http.MethodPost, path(convSeedID(2048, 1)), nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, convDo(t, srv, ln, http.MethodPost, "/2049/messages/"+convSeedID(2049, 3)+"/remind", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)

	// 只提醒 user_ids 里在群中且未读的人；没有需要提醒的人时不计入 30 分钟。
	r = convDo(t, srv, wl.AccessToken, http.MethodPost, path(convSeedID(1024, 350)), protocol.MsgRemindRequest{UserIDs: []int64{21, 12}})
	if v := convOK[protocol.MsgRemindResponse](t, r, http.StatusOK); len(v.UserIDs) != 0 {
		t.Fatalf("remind read members = %+v", v)
	}
	r = convDo(t, srv, wl.AccessToken, http.MethodPost, path(convSeedID(1024, 350)), protocol.MsgRemindRequest{UserIDs: []int64{31, 17}})
	if v := convOK[protocol.MsgRemindResponse](t, r, http.StatusOK); fmt.Sprint(v.UserIDs) != "[17 31]" || v.OnlineCount != 0 {
		t.Fatalf("remind selected = %+v", v)
	}

	// 超过 3 天：把第 354 条（李娜发的）的 HLC 改到 4 天前。
	s.mu.Lock()
	old := time.Now().Add(-4 * 24 * time.Hour).UnixMilli()
	s.convs[1024].msgs[353].HLC = strconv.FormatInt(old<<16, 10)
	s.mu.Unlock()
	e := apiErr(t, convDo(t, srv, ln, http.MethodPost, path(convSeedID(1024, 354)), nil), http.StatusForbidden, protocol.CodeConvRemindExpired)
	if !strings.Contains(convDetails(e), `"limit_seconds":259200`) {
		t.Fatalf("details = %v", e.Details)
	}
}

func TestConvForwardTooLarge(t *testing.T) {
	msg := func(kind string, n int) protocol.Message {
		return protocol.Message{Kind: kind, Content: mustJSON(protocol.TextContent{Text: strings.Repeat("<", n)})} // 编码后每个 6 字节
	}
	for _, tc := range []struct {
		mode, kind string
		n, each    int
		want       bool
	}{
		{"merged", "text", 8, 5000, false}, {"merged", "text", 9, 5000, true}, {"merged", "chat_record", 9, 5000, false},
		{"each", "text", 34, 5000, false}, {"each", "text", 35, 5000, true},
	} {
		if got := convForwardTooLarge(slices.Repeat([]protocol.Message{msg(tc.kind, tc.each)}, tc.n), tc.mode); got != tc.want {
			t.Errorf("%s %d 条 %s = %v", tc.mode, tc.n, tc.kind, got)
		}
	}
}

func TestConvForward(t *testing.T) {
	_, srv := newTestServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	tok := l.AccessToken
	fwd := func(id int, ids []string, mode string, targets ...int64) result {
		return convDo(t, srv, tok, http.MethodPost, "/1024/forward",
			protocol.ConvForwardRequest{ID: msgID(id), MsgIDs: ids, Mode: mode, TargetConvIDs: targets})
	}
	last := "0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60"

	resp := convOK[protocol.ConvForwardResponse](t, fwd(1, []string{last, convSeedID(1024, 355)}, protocol.ConvForwardMerged, 2048, 1102), http.StatusOK)
	if len(resp.Items) != 2 || len(resp.Items[0].MsgIDs) != 1 || resp.Items[1].Err == nil || resp.Items[1].Err.Code != protocol.CodeConvMuted {
		t.Fatalf("merged = %+v", resp)
	}
	m := convLast(t, srv, tok, 2048, 1)[0]
	cr := decode[protocol.ChatRecordContent](t, m.Content)
	if m.ID != resp.Items[0].MsgIDs[0] || m.Kind != protocol.MsgKindChatRecord || m.SenderID != 9 || cr.Title != "信息技术部的聊天记录" ||
		len(cr.Items) != 2 || cr.Items[0].SenderName != "张伟" || cr.Items[1].SenderName != "李娜" || cr.Items[1].SentAt.IsZero() {
		t.Fatalf("chat_record = %+v %+v", m, cr)
	}
	// 同一个 id 重试返回第一次的结果，不重复写入；内容不同返回 conflict。
	if again := convOK[protocol.ConvForwardResponse](t, fwd(1, []string{convSeedID(1024, 355), last}, protocol.ConvForwardMerged, 2048, 1102),
		http.StatusOK); again.Items[0].MsgIDs[0] != resp.Items[0].MsgIDs[0] || convLast(t, srv, tok, 2048, 1)[0].Seq != m.Seq {
		t.Fatalf("retry = %+v", again)
	}
	apiErr(t, fwd(1, []string{last}, protocol.ConvForwardMerged, 2048), http.StatusConflict, protocol.CodeConflict)

	resp = convOK[protocol.ConvForwardResponse](t, fwd(2, []string{last}, protocol.ConvForwardEach, 2049, 2050), http.StatusOK)
	if len(resp.Items[0].MsgIDs) != 1 || resp.Items[1].Err == nil || resp.Items[1].Err.Code != protocol.CodeNotFound {
		t.Fatalf("each = %+v", resp)
	}
	m = convLast(t, srv, tok, 2049, 1)[0]
	if tc := decode[protocol.TextContent](t, m.Content); m.Kind != protocol.MsgKindText || tc.Text != "明天上午十点评审，地点三楼 301，记得带电脑。" || m.SenderID != 9 {
		t.Fatalf("each msg = %+v", m)
	}

	e := apiErr(t, fwd(3, []string{last, convSeedID(1024, 351)}, protocol.ConvForwardEach, 2049), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if !strings.Contains(convDetails(e), convSeedID(1024, 351)) {
		t.Fatalf("details = %v", e.Details)
	}
	e = apiErr(t, fwd(4, []string{convSeedID(2048, 1)}, protocol.ConvForwardEach, 2049), http.StatusNotFound, protocol.CodeNotFound)
	if !strings.Contains(convDetails(e), convSeedID(2048, 1)) {
		t.Fatalf("details = %v", e.Details)
	}
	apiErr(t, fwd(5, []string{last}, "copy", 2049), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, fwd(6, []string{last}, protocol.ConvForwardEach, 2049, 2049), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, fwd(7, []string{last}, protocol.ConvForwardEach, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, fwd(8, nil, protocol.ConvForwardEach, 2049), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, tok, http.MethodPost, "/1024/forward", protocol.ConvForwardRequest{ID: "x", MsgIDs: []string{last},
		Mode: protocol.ConvForwardEach, TargetConvIDs: []int64{2049}}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, convDo(t, srv, tok, http.MethodPost, "/2050/forward", protocol.ConvForwardRequest{ID: msgID(9), MsgIDs: []string{last},
		Mode: protocol.ConvForwardEach, TargetConvIDs: []int64{2049}}), http.StatusNotFound, protocol.CodeNotFound)

	// 每人每分钟 20 次：上面计了 4 次（同一 id 的重试、字段错误、来源会话不存在不计）。
	for i := 0; i < 16; i++ {
		convOK[protocol.ConvForwardResponse](t, fwd(100+i, []string{last}, protocol.ConvForwardEach, 2050), http.StatusOK)
	}
	apiErr(t, fwd(200, []string{last}, protocol.ConvForwardEach, 2050), http.StatusTooManyRequests, protocol.CodeRateLimited)
}

func TestConvForwardFiles(t *testing.T) {
	_, srv := newTestServer(t)
	l := login(t, srv, "IT0012", protocol.PlatformWindows) // 张伟上传了 5202
	c := authed(t, srv, l)
	img := protocol.MsgSendRequest{ID: msgID(1), ConvID: 2048, Kind: protocol.MsgKindImage,
		Content: mustJSON(protocol.ImageContent{File: protocol.FileRef{ID: 5202}, Width: 640, Height: 480})}
	sent := ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, img))
	r := convDo(t, srv, l.AccessToken, http.MethodPost, "/2048/forward", protocol.ConvForwardRequest{ID: msgID(2),
		MsgIDs: []string{msgID(1)}, Mode: protocol.ConvForwardEach, TargetConvIDs: []int64{1024}})
	resp := convOK[protocol.ConvForwardResponse](t, r, http.StatusOK)
	if len(resp.Items) != 1 || len(resp.Items[0].MsgIDs) != 1 || sent.Seq != 89 {
		t.Fatalf("forward image = %+v", resp)
	}
	m := convLast(t, srv, l.AccessToken, 1024, 1)[0]
	ic := decode[protocol.ImageContent](t, m.Content)
	if m.Kind != protocol.MsgKindImage || ic.File.ID == 5202 || ic.File.Name != "机房照片.png" || ic.Width != 640 {
		t.Fatalf("forwarded image = %+v", ic)
	}
}

// 合并转发：聊天记录里的文件，目标会话的成员能下载、取缩略图，别人不能；聊天记录撤回后谁都不能。
func TestConvForwardRecordFiles(t *testing.T) {
	_, srv := newTestServer(t)
	zw := login(t, srv, "IT0012", protocol.PlatformWindows) // 张伟
	wq := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	ln := login(t, srv, "IT0002", protocol.PlatformWindows).AccessToken
	c := authed(t, srv, zw)
	get := func(id int64, suffix, token string) fileResp {
		return fileRaw(t, srv, http.MethodGet, fmt.Sprintf("/api/v1/files/%d%s", id, suffix), token, nil, nil)
	}
	// 张伟在信息技术部群（1024）里发图片、文件，合并转发到和王强的单聊（2048），李娜不在里面。
	ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, protocol.MsgSendRequest{ID: msgID(1), ConvID: 1024, Kind: protocol.MsgKindImage,
		Content: mustJSON(protocol.ImageContent{File: protocol.FileRef{ID: 5202}, Width: 640, Height: 480})}))
	ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, protocol.MsgSendRequest{ID: msgID(2), ConvID: 1024, Kind: protocol.MsgKindFile,
		Content: mustJSON(protocol.FileContent{File: protocol.FileRef{ID: 5202}})}))
	forward := func(reqID int) (string, []int64) {
		t.Helper()
		resp := convOK[protocol.ConvForwardResponse](t, convDo(t, srv, zw.AccessToken, http.MethodPost, "/1024/forward", protocol.ConvForwardRequest{
			ID: msgID(reqID), MsgIDs: []string{msgID(1), msgID(2)}, Mode: protocol.ConvForwardMerged, TargetConvIDs: []int64{2048}}), http.StatusOK)
		m := convLast(t, srv, wq, 2048, 1)[0]
		ids := convMsgFileIDs(m.Kind, m.Content)
		if m.ID != resp.Items[0].MsgIDs[0] || m.Kind != protocol.MsgKindChatRecord || len(ids) != 2 || ids[0] == ids[1] {
			t.Fatalf("chat_record = %+v %v", m, ids)
		}
		return m.ID, ids
	}
	recall := func(id string) { // 用新连接，前面转发的推送不会混在响应前面
		t.Helper()
		ok[protocol.MsgRecallResponse](t, authed(t, srv, zw).request(protocol.FrameMsgRecall, protocol.MsgRecallRequest{ConvID: 2048, MsgID: id}))
	}

	want := get(5202, "/download", wq).body
	record, ids := forward(3)
	for _, id := range ids {
		if r := get(id, "/download", wq); r.status != http.StatusOK || !bytes.Equal(r.body, want) {
			t.Fatalf("王强下载 %d = %d，%d 字节", id, r.status, len(r.body))
		}
		if r := get(id, "/thumbnail", wq); r.status != http.StatusOK {
			t.Fatalf("王强取缩略图 %d = %d", id, r.status)
		}
		fileErr(t, get(id, "/download", ln), http.StatusNotFound, protocol.CodeNotFound)
	}
	recall(record)
	// 再转一次，没有人下载过就撤回：结果一样，转发人自己也不能下载。
	record, more := forward(4)
	recall(record)
	for _, id := range append(ids, more...) {
		for _, tok := range []string{wq, zw.AccessToken} {
			fileErr(t, get(id, "/download", tok), http.StatusGone, protocol.CodeFileGone)
			fileErr(t, get(id, "/thumbnail", tok), http.StatusGone, protocol.CodeFileGone)
		}
		fileErr(t, get(id, "/download", ln), http.StatusNotFound, protocol.CodeNotFound)
	}
}

func TestConvReadsFilesCommonGroups(t *testing.T) {
	_, srv := newTestServer(t)
	wq := login(t, srv, "IT0021", protocol.PlatformWindows).AccessToken
	ll := login(t, srv, "IT0002", protocol.PlatformWindows)

	reads := convOK[protocol.ConvReadsResponse](t, convDo(t, srv, wq, http.MethodGet, "/1024/reads", nil), http.StatusOK).Items
	if fmt.Sprint(reads) != "[{9 353 0} {21 356 0} {17 300 0} {31 0 0}]" {
		t.Fatalf("reads = %v", reads)
	}
	apiErr(t, convDo(t, srv, wq, http.MethodGet, "/2050/reads", nil), http.StatusNotFound, protocol.CodeNotFound)

	files := convOK[protocol.ConvFilesResponse](t, convDo(t, srv, wq, http.MethodGet, "/1024/files", nil), http.StatusOK)
	if files.Items == nil || len(files.Items) != 0 {
		t.Fatalf("files = %+v", files)
	}
	c := authed(t, srv, ll)
	req := protocol.MsgSendRequest{ID: msgID(1), ConvID: 1024, Kind: protocol.MsgKindFile, Content: json.RawMessage(`{"file":{"id":5200}}`)}
	sent := ok[protocol.MsgSendResponse](t, c.request(protocol.FrameMsgSend, req))
	if fc := decode[protocol.FileContent](t, sent.Content); fc.File.ID != 5200 || fc.File.Name == "" || fc.File.Size == 0 || fc.File.Mime == "" {
		t.Fatalf("file content = %+v", fc)
	}
	files = convOK[protocol.ConvFilesResponse](t, convDo(t, srv, wq, http.MethodGet, "/1024/files", nil), http.StatusOK)
	if len(files.Items) != 1 || files.Items[0].File.ID != 5200 || files.Items[0].Seq != 357 || files.Items[0].SenderID != 21 {
		t.Fatalf("files = %+v", files)
	}
	apiErr(t, convDo(t, srv, wq, http.MethodGet, "/1024/files?limit=0", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)

	zw := login(t, srv, "IT0012", protocol.PlatformWindows).AccessToken
	gs := convOK[protocol.ConvCommonGroupsResponse](t, call(t, srv, http.MethodGet, "/api/v1/convs/common-groups?user_id=9", zw, "", nil), http.StatusOK).Items
	if len(gs) != 3 || gs[0].ID != 1024 || gs[1].ID != 1102 || gs[2].ID != 1101 || gs[0].MemberCount != 4 {
		t.Fatalf("common groups = %+v", gs)
	}
	convDo(t, srv, zw, http.MethodPatch, "/1101/settings", map[string]any{"hidden": true})
	if mine := convOK[protocol.ConvCommonGroupsResponse](t, call(t, srv, http.MethodGet, "/api/v1/convs/common-groups?user_id=17", zw, "", nil), http.StatusOK).Items; len(mine) != 3 || mine[2].ID != 1101 {
		t.Fatalf("本人的群 = %+v", mine) // 从列表移除的也在
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/convs/common-groups", zw, "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
}

func TestConvMsgSendFiles(t *testing.T) {
	_, srv := newTestServer(t)
	wq := connect(t, srv, "IT0021", protocol.PlatformWindows)
	zw := connect(t, srv, "IT0012", protocol.PlatformAndroid)
	send := func(c *client, n int, convID int64, kind string, content any) frame {
		return c.request(protocol.FrameMsgSend, protocol.MsgSendRequest{ID: msgID(n), ConvID: convID, Kind: kind, Content: mustJSON(content)})
	}

	// 张伟发自己上传的图片：本会话还没引用过，直接用这个文件。
	r := ok[protocol.MsgSendResponse](t, send(zw, 1, 2048, protocol.MsgKindImage, protocol.ImageContent{File: protocol.FileRef{ID: 5202}, Width: 640, Height: 480}))
	if ic := decode[protocol.ImageContent](t, r.Content); ic.File.ID != 5202 || ic.File.Mime != "image/png" || ic.File.Size == 0 {
		t.Fatalf("image = %+v", ic)
	}
	if f := wq.read(); f.T != protocol.FrameMsgPush {
		t.Fatalf("push = %+v", f)
	}
	// 王强能看到这条消息，可以把同一个文件发到别的会话：为那个会话新建文件记录。
	r = ok[protocol.MsgSendResponse](t, send(wq, 2, 2049, protocol.MsgKindImage, protocol.ImageContent{File: protocol.FileRef{ID: 5202}, Width: 640, Height: 480}))
	if ic := decode[protocol.ImageContent](t, r.Content); ic.File.ID == 5202 || ic.File.Name != "机房照片.png" {
		t.Fatalf("image in another conv = %+v", ic)
	}
	r = ok[protocol.MsgSendResponse](t, send(wq, 3, 1024, protocol.MsgKindSticker, protocol.StickerContent{File: protocol.FileRef{ID: 5300}, Width: 1, Height: 9}))
	if sc := decode[protocol.StickerContent](t, r.Content); sc.File.ID == 5300 || sc.File.Name != "收到.gif" || sc.Width != 120 || sc.Height != 120 {
		t.Fatalf("sticker = %+v", sc)
	}
	r = ok[protocol.MsgSendResponse](t, send(wq, 4, 1101, protocol.MsgKindFile, protocol.FileContent{File: protocol.FileRef{ID: 5204},
		Quote: &protocol.MsgQuote{MsgID: convSeedID(1101, 12)}}))
	if fc := decode[protocol.FileContent](t, r.Content); fc.File.ID != 5204 || fc.Quote == nil || fc.Quote.Seq != 12 {
		t.Fatalf("file = %+v", fc)
	}

	for _, tc := range []struct {
		name    string
		n       int
		convID  int64
		kind    string
		content any
		code    string
	}{
		{"不是图片", 10, 1101, protocol.MsgKindImage, protocol.ImageContent{File: protocol.FileRef{ID: 5204}, Width: 1, Height: 1}, protocol.CodeInvalidRequest},
		{"没有宽高", 11, 2048, protocol.MsgKindImage, protocol.ImageContent{File: protocol.FileRef{ID: 5202}}, protocol.CodeInvalidRequest},
		{"无权引用", 12, 1024, protocol.MsgKindFile, protocol.FileContent{File: protocol.FileRef{ID: 5201}}, protocol.CodeNotFound},
		{"文件不存在", 13, 1024, protocol.MsgKindFile, protocol.FileContent{File: protocol.FileRef{ID: 99999}}, protocol.CodeNotFound},
		{"表情带引用", 14, 1024, protocol.MsgKindSticker, map[string]any{"file": map[string]any{"id": 5300}, "width": 1, "height": 1,
			"quote": map[string]any{"msg_id": convSeedID(1024, 1)}}, protocol.CodeInvalidRequest},
		{"引用不存在", 15, 1024, protocol.MsgKindFile, protocol.FileContent{File: protocol.FileRef{ID: 5204}, Quote: &protocol.MsgQuote{MsgID: convSeedID(2048, 1)}},
			protocol.CodeInvalidRequest},
	} {
		if f := send(wq, tc.n, tc.convID, tc.kind, tc.content); errCode(f) != tc.code {
			t.Errorf("%s: got %+v, want %s", tc.name, f.Err, tc.code)
		}
	}
}

func TestConvRecall(t *testing.T) {
	_, srv := newTestServer(t)
	wq := connect(t, srv, "IT0021", protocol.PlatformWindows)
	zw := connect(t, srv, "IT0012", protocol.PlatformAndroid)
	ln := connect(t, srv, "IT0002", protocol.PlatformAndroid)
	recall := func(c *client, convID int64, id string) frame {
		return c.request(protocol.FrameMsgRecall, protocol.MsgRecallRequest{ConvID: convID, MsgID: id})
	}

	ok[protocol.MsgSendResponse](t, wq.request(protocol.FrameMsgSend, textReq(2048, 1, protocol.TextContent{Text: "发错了"})))
	ok[protocol.MsgSendResponse](t, wq.request(protocol.FrameMsgSend, textReq(2048, 9, protocol.TextContent{Text: "看这条", Quote: &protocol.MsgQuote{MsgID: msgID(1)}})))
	for range 2 {
		if f := zw.read(); f.T != protocol.FrameMsgPush {
			t.Fatalf("push = %+v", f)
		}
	}
	r := ok[protocol.MsgRecallResponse](t, recall(wq, 2048, msgID(1)))
	if r.Recalled.By != 9 || r.Recalled.At.IsZero() {
		t.Fatalf("recall = %+v", r)
	}
	for _, c := range []*client{wq, zw} { // 撤回人自己的终端也收到，排在响应之后
		f := c.read()
		m := decode[protocol.Message](t, f.D)
		if sc := convSys(t, m); sc.Event != protocol.SysEventRecall || sc.MsgID != msgID(1) || sc.MsgSenderID != 9 || sc.ActorID != 9 || sc.MsgSenderKind != "" {
			t.Fatalf("recall event = %+v", sc)
		}
	}
	if again := ok[protocol.MsgRecallResponse](t, recall(wq, 2048, msgID(1))); !again.Recalled.At.Equal(r.Recalled.At) {
		t.Fatalf("recall again = %+v", again)
	}
	h := convLast(t, srv, login(t, srv, "IT0021", protocol.PlatformAndroid).AccessToken, 2048, 3)
	if h[0].Recalled == nil || h[0].Content != nil || h[2].Seq != 91 {
		t.Fatalf("history = %+v", h)
	}
	if c := decode[protocol.TextContent](t, h[1].Content); c.Text != "看这条" || c.Quote.Seq != 89 || c.Quote.Summary != "" {
		t.Fatalf("引用 = %+v %+v", c, c.Quote)
	}

	// 群管理员随时能撤回别人的消息（第 355 条是张伟发的）。
	if r := ok[protocol.MsgRecallResponse](t, recall(ln, 1024, convSeedID(1024, 355))); r.Recalled.By != 21 {
		t.Fatalf("admin recall = %+v", r)
	}
	if f := zw.read(); f.T != protocol.FrameMsgPush {
		t.Fatalf("push = %+v", f)
	}
	if f := wq.read(); f.T != protocol.FrameMsgPush {
		t.Fatalf("push = %+v", f)
	}
	for _, tc := range []struct {
		name string
		f    frame
		code string
	}{
		{"别人的消息", recall(zw, 2048, convSeedID(2048, 87)), protocol.CodeForbidden},
		{"超过 2 分钟", recall(wq, 2048, convSeedID(2048, 87)), protocol.CodeRecallExpired},
		{"system 消息", recall(wq, 2048, h[2].ID), protocol.CodeInvalidRequest},
		{"缺字段", recall(wq, 0, ""), protocol.CodeInvalidRequest},
		{"不是成员", recall(wq, 2050, convSeedID(2050, 1)), protocol.CodeNotFound},
		{"消息不在本会话", recall(wq, 2048, convSeedID(2049, 1)), protocol.CodeNotFound},
	} {
		if errCode(tc.f) != tc.code {
			t.Errorf("%s: got %+v, want %s", tc.name, tc.f.Err, tc.code)
		}
	}
	if f := recall(wq, 2048, convSeedID(2048, 87)); !strings.Contains(convDetails(*f.Err), `"limit_seconds":120`) {
		t.Fatalf("details = %v", f.Err.Details)
	}

	// 撤回的文件不能再引用。
	file := protocol.MsgSendRequest{ID: msgID(2), ConvID: 2048, Kind: protocol.MsgKindFile, Content: json.RawMessage(`{"file":{"id":5203}}`)}
	ok[protocol.MsgSendResponse](t, zw.request(protocol.FrameMsgSend, file))
	ok[protocol.MsgRecallResponse](t, recall(zw, 2048, msgID(2)))
	zw.read() // 撤回事件
	file.ID = msgID(3)
	if f := zw.request(protocol.FrameMsgSend, file); errCode(f) != protocol.CodeNotFound {
		t.Fatalf("reuse recalled file: %+v", f)
	}
}

func TestConvWatchReadPush(t *testing.T) {
	_, srv := newTestServer(t)
	wq := connect(t, srv, "IT0021", protocol.PlatformWindows)
	zw := connect(t, srv, "IT0012", protocol.PlatformAndroid)

	ok[struct{}](t, wq.request(protocol.FrameConvWatch, protocol.ConvWatchRequest{ConvID: ptrOf[int64](1024)}))
	ok[protocol.ReadMarkResponse](t, zw.request(protocol.FrameReadMark, protocol.ReadMarkRequest{ConvID: 1024, ReadSeq: 350}))
	f := wq.read()
	if p := decode[protocol.ReadPush](t, f.D); f.T != protocol.FrameReadPush || p.ConvID != 1024 || len(p.Members) != 1 ||
		p.Members[0].UserID != 17 || p.Members[0].ReadSeq != 350 || p.Self != nil {
		t.Fatalf("read.push = %+v", f)
	}
	ok[struct{}](t, wq.request(protocol.FrameConvWatch, protocol.ConvWatchRequest{ConvID: ptrOf[int64](0)}))
	ok[protocol.ReadMarkResponse](t, zw.request(protocol.FrameReadMark, protocol.ReadMarkRequest{ConvID: 1024, ReadSeq: 352}))
	wq.write(`{"t":"ping"}`)
	if f := wq.read(); f.T != protocol.FramePong {
		t.Fatalf("pushed after unwatch: %+v", f)
	}
	if f := wq.request(protocol.FrameConvWatch, protocol.ConvWatchRequest{ConvID: ptrOf[int64](2050)}); errCode(f) != protocol.CodeNotFound {
		t.Fatalf("watch non-member: %+v", f)
	}
	if f := wq.request(protocol.FrameConvWatch, map[string]any{}); errCode(f) != protocol.CodeInvalidRequest {
		t.Fatalf("watch without conv_id: %+v", f)
	}
}

func TestConvUserDisabled(t *testing.T) {
	s, srv := newTestServer(t)
	ln := login(t, srv, "IT0002", protocol.PlatformWindows)
	c := authed(t, srv, ln)
	s.mu.Lock()
	s.users[9].disabled = true
	s.convUserDisabled(9)
	s.mu.Unlock()

	v := convOK[protocol.Conv](t, convDo(t, srv, ln.AccessToken, http.MethodGet, "/1101", nil), http.StatusOK)
	if v.OwnerID != 21 || v.Role != protocol.ConvRoleOwner {
		t.Fatalf("1101 after disable = %+v", v)
	}
	if sc := convSys(t, *v.LastMsg); sc.Event != protocol.SysEventOwnerTransferred || sc.ActorID != 0 || fmt.Sprint(sc.UserIDs) != "[21]" {
		t.Fatalf("owner_transferred = %+v", sc)
	}
	ms := convOK[protocol.ConvMembersResponse](t, convDo(t, srv, ln.AccessToken, http.MethodGet, "/1101/members", nil), http.StatusOK).Items
	if ms[0].User.ID != 21 || ms[1].User.ID != 9 || !ms[1].Disabled {
		t.Fatalf("members = %+v", ms)
	}
	if d := convOK[protocol.Conv](t, convDo(t, srv, ln.AccessToken, http.MethodGet, "/2049", nil), http.StatusOK); d.ReadonlyReason != protocol.ConvReadonlyPeerDisabled {
		t.Fatalf("direct with disabled peer = %+v", d)
	}
	c.read() // owner_transferred 的 msg.push
	if f := c.request(protocol.FrameMsgSend, textReq(2049, 1, protocol.TextContent{Text: "hi"})); errCode(f) != protocol.CodeConvPeerDisabled {
		t.Fatalf("send to disabled peer: %+v", f)
	}
}
