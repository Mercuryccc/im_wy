package stub

// 在线状态（查询、设置本人状态、本终端空闲）：docs/api/http/org.md 的接口桩。
// 有 WebSocket 连接即在线；手动状态和各终端的空闲标记放在 org 模块的状态里，不推送。

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const (
	orgPresenceMaxIDs  = 500
	orgPresenceNoteMax = 20
)

// orgManual 是本人手动设置的状态：busy 或 away。
type orgManual struct {
	status string
	note   string
}

// orgPresenceOf 算 u 的在线状态；viewer 是本人时带 manual。调用方持有 mu。
func (s *Server) orgPresenceOf(viewer, u *user) protocol.OrgPresence {
	st := orgSt(s)
	m, manual := st.manual[u.id]
	p := protocol.OrgPresence{UserID: u.id, Status: protocol.OrgPresenceOffline}
	if viewer.id == u.id {
		p.Manual = manual
	}
	conns := s.connsOf(u.id)
	switch {
	case len(conns) == 0:
	case manual:
		p.Status, p.Note = m.status, m.note
	case !slices.ContainsFunc(conns, func(c *wsConn) bool { return st.idle[c.deviceID] != c }):
		p.Status = protocol.OrgPresenceAway
	default:
		p.Status = protocol.OrgPresenceOnline
	}
	return p
}

func (s *Server) orgPresence(c *gin.Context) {
	raw := strings.Join(c.QueryArray("user_ids"), ",")
	if raw == "" {
		reply(c, 0, nil, badField("user_ids", "required"))
		return
	}
	var ids []int64
	for _, part := range strings.Split(raw, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || id <= 0 {
			reply(c, 0, nil, badField("user_ids", "invalid"))
			return
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) > orgPresenceMaxIDs {
		reply(c, 0, nil, badField("user_ids", "too_many"))
		return
	}
	viewer := s.curUser(c)
	items := []protocol.OrgPresence{}
	for _, id := range ids {
		if u := s.users[id]; u != nil {
			items = append(items, s.orgPresenceOf(viewer, u))
		}
	}
	reply(c, http.StatusOK, protocol.OrgPresenceListResponse{Items: items}, nil)
}

func (s *Server) orgSetPresence(c *gin.Context) {
	var req protocol.OrgSetPresenceRequest
	if !bindJSON(c, &req) {
		return
	}
	fields := map[string]any{}
	switch req.Status {
	case protocol.OrgPresenceBusy, protocol.OrgPresenceAway, protocol.OrgPresenceOnline:
	case "":
		fields["status"] = "required"
	default:
		fields["status"] = "invalid"
	}
	if utf8.RuneCountInString(req.Note) > orgPresenceNoteMax {
		fields["note"] = "too_long"
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	u := s.curUser(c)
	st := orgSt(s)
	if req.Status == protocol.OrgPresenceOnline {
		delete(st.manual, u.id)
	} else {
		st.manual[u.id] = orgManual{status: req.Status, note: req.Note}
	}
	reply(c, http.StatusOK, s.orgPresenceOf(u, u), nil)
}

func (s *Server) orgSetIdle(c *gin.Context) {
	var req struct {
		Idle *bool `json:"idle"`
	}
	if !bindJSON(c, &req) {
		return
	}
	if req.Idle == nil {
		reply(c, 0, nil, badField("idle", "required"))
		return
	}
	deviceID := curSession(c).deviceID
	st := orgSt(s)
	if conn := s.conns[deviceID]; *req.Idle && conn != nil {
		st.idle[deviceID] = conn
	} else {
		delete(st.idle, deviceID)
	}
	c.Status(http.StatusNoContent)
}
