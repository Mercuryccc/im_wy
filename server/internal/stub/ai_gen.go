package stub

// AI 助手的会话总结、写作辅助与公告起草、知识库问答：docs/api/http/ai.md 对应章节的接口桩。
// 结果都由模板生成；知识库只在内置的几份示例制度文件里按关键词匹配。

import (
	"fmt"
	"net/http"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// ---- 会话总结 ----

func (s *Server) aiHandleSummary(c *gin.Context) {
	var req protocol.AISummaryRequest
	if !bindJSON(c, &req) {
		return
	}
	u := s.curUser(c)
	fields := map[string]any{}
	if req.ConvID <= 0 {
		fields["conv_id"] = "required"
	}
	if req.Range != protocol.AISummaryUnread && req.Range != protocol.AISummaryToday {
		fields["range"] = "invalid"
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	cv := s.convs[req.ConvID]
	if cv == nil || cv.members[u.id] == nil || !convActive(cv.members[u.id]) {
		reply(c, 0, nil, aiNotMember())
		return
	}
	mem := cv.members[u.id]
	all := int64(len(cv.msgs)) + 1
	var msgs []protocol.Message
	switch req.Range {
	case protocol.AISummaryUnread:
		for _, m := range aiVisible(cv, mem, mem.readSeq, all) {
			if m.SenderKind != protocol.SenderUser || m.SenderID != u.id {
				msgs = append(msgs, m)
			}
		}
	case protocol.AISummaryToday:
		start := aiDayStart(s.aiNow())
		for _, m := range aiVisible(cv, mem, 0, all) {
			if !aiSentAt(m).Before(start) {
				msgs = append(msgs, m)
			}
		}
	}
	if len(msgs) == 0 {
		reply(c, 0, nil, fail(http.StatusBadRequest, protocol.CodeAINoContent, "这段时间没有可总结的消息", nil))
		return
	}
	truncated := len(msgs) > aiSummaryMax
	if truncated {
		msgs = msgs[len(msgs)-aiSummaryMax:]
	}
	slices.SortStableFunc(msgs, func(a, b protocol.Message) int { return aiSentAt(a).Compare(aiSentAt(b)) })
	prompt := s.aiContext(msgs)
	plan, e := s.aiPrepare(u, protocol.AIFeatureSummary, req.ModelID, prompt)
	if e != nil {
		aiReply(c, 0, nil, e)
		return
	}
	t := &aiTask{userID: u.id, deviceID: curSession(c).deviceID, feature: protocol.AIFeatureSummary, convID: cv.id}
	t.meta.Summary = &protocol.AISummaryMeta{Range: req.Range, ConvID: cv.id, MsgCount: len(msgs), Truncated: truncated}
	reply(c, http.StatusOK, s.aiLaunch(t, plan, prompt, s.aiSummaryText(msgs)), nil)
}

// aiSummaryText 是模板总结：条数和参与的人，加最近 3 条消息，每行一个要点。
func (s *Server) aiSummaryText(msgs []protocol.Message) string {
	var names []string
	for _, m := range msgs {
		if n := s.aiSenderName(m); !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	who := strings.Join(names[:min(5, len(names))], "、")
	if len(names) > 5 {
		who += fmt.Sprintf("等 %d 人", len(names))
	}
	lines := []string{fmt.Sprintf("这段时间共有 %d 条消息，参与的有%s。", len(msgs), who)}
	for _, m := range msgs[max(0, len(msgs)-3):] {
		lines = append(lines, fmt.Sprintf("%s：%s", s.aiSenderName(m), truncate(aiMsgText(m), 40)))
	}
	lines = append(lines, "（以上要点由接口桩按最近的消息拼成，不是模型生成的总结。）")
	return strings.Join(lines, "\n")
}

// ---- 写作辅助 ----

// aiWriteActions 是各场景可用的动作。
var aiWriteActions = map[string][]string{
	protocol.AIWriteSceneChat: {protocol.AIWriteRewrite, protocol.AIWritePolish, protocol.AIWriteShorten,
		protocol.AIWriteExpand, protocol.AIWriteTranslate, protocol.AIWriteReply},
	protocol.AIWriteSceneNotice: {protocol.AIWriteDraft, protocol.AIWritePolish},
}

// aiWriteNeedText 是 text 必填的动作。
var aiWriteNeedText = []string{protocol.AIWriteRewrite, protocol.AIWritePolish, protocol.AIWriteShorten,
	protocol.AIWriteExpand, protocol.AIWriteTranslate}

func aiWritingFields(req protocol.AIWritingRequest) map[string]any {
	fields := map[string]any{}
	actions, okScene := aiWriteActions[req.Scene]
	if !okScene {
		fields["scene"] = "invalid"
	}
	known := slices.Contains(aiWriteActions[protocol.AIWriteSceneChat], req.Action) || req.Action == protocol.AIWriteDraft
	switch {
	case !known:
		fields["action"] = "invalid"
	case okScene && !slices.Contains(actions, req.Action):
		fields["action"] = "scene_mismatch"
	}
	switch {
	case slices.Contains(aiWriteNeedText, req.Action) && strings.TrimSpace(req.Text) == "":
		fields["text"] = "required"
	case req.Action == protocol.AIWriteDraft && req.Text != "":
		fields["text"] = "not_allowed"
	case aiRunes(req.Text) > aiWritingMax:
		fields["text"] = "too_long"
	}
	switch {
	case req.Action == protocol.AIWriteDraft && strings.TrimSpace(req.Instruction) == "":
		fields["instruction"] = "required"
	case aiRunes(req.Instruction) > aiInstructionMax:
		fields["instruction"] = "too_long"
	}
	switch {
	case req.Action == protocol.AIWriteTranslate && req.TargetLang == "":
		fields["target_lang"] = "required"
	case req.TargetLang != "" && req.TargetLang != protocol.AILangZH && req.TargetLang != protocol.AILangEN:
		fields["target_lang"] = "invalid"
	}
	if req.Action == protocol.AIWriteReply && req.ConvID <= 0 {
		fields["conv_id"] = "required"
	}
	return fields
}

func (s *Server) aiHandleWriting(c *gin.Context) {
	var req protocol.AIWritingRequest
	if !bindJSON(c, &req) {
		return
	}
	u := s.curUser(c)
	if fields := aiWritingFields(req); len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	if req.Scene == protocol.AIWriteSceneNotice && !isSysadmin(u) && len(s.adminDepts(u)) == 0 {
		reply(c, 0, nil, forbidden("只有能发布公告的人可以用 AI 起草公告"))
		return
	}
	var convID int64
	var ctx, last string
	if req.Action == protocol.AIWriteReply {
		cv := s.convs[req.ConvID]
		if cv == nil || cv.members[u.id] == nil || !convActive(cv.members[u.id]) {
			reply(c, 0, nil, aiNotMember())
			return
		}
		msgs := aiVisible(cv, cv.members[u.id], 0, int64(len(cv.msgs))+1)
		if len(msgs) == 0 {
			reply(c, 0, nil, fail(http.StatusBadRequest, protocol.CodeAINoContent, "会话里还没有可参考的消息", nil))
			return
		}
		msgs = msgs[max(0, len(msgs)-aiReplyContext):]
		convID, ctx, last = cv.id, s.aiContext(msgs), aiMsgText(msgs[len(msgs)-1])
	}
	prompt := ctx + req.Instruction + "\n" + req.Text
	plan, e := s.aiPrepare(u, protocol.AIFeatureWriting, req.ModelID, prompt)
	if e != nil {
		aiReply(c, 0, nil, e)
		return
	}
	t := &aiTask{userID: u.id, deviceID: curSession(c).deviceID, feature: protocol.AIFeatureWriting,
		action: req.Action, convID: convID}
	reply(c, http.StatusOK, s.aiLaunch(t, plan, prompt, aiWriteText(req, last)), nil)
}

// aiPeriod 给句子补上句号。
func aiPeriod(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s[len(s)-1:], ".!?") || strings.HasSuffix(s, "。") ||
		strings.HasSuffix(s, "！") || strings.HasSuffix(s, "？") {
		return s
	}
	return s + "。"
}

// aiWriteText 是写作辅助的模板结果（纯文本；公告按空行分段）。last 是回复建议参考的最后一条消息。
func aiWriteText(req protocol.AIWritingRequest, last string) string {
	text := strings.TrimSpace(req.Text)
	switch req.Action {
	case protocol.AIWriteRewrite:
		return "换个说法：" + aiPeriod(text)
	case protocol.AIWritePolish:
		if req.Scene == protocol.AIWriteSceneNotice {
			var paras []string
			for _, p := range strings.Split(text, "\n\n") {
				if p = strings.TrimSpace(p); p != "" {
					paras = append(paras, aiPeriod(p))
				}
			}
			return strings.Join(paras, "\n\n") + "\n\n特此通知。"
		}
		return "您好，" + aiPeriod(text) + "如有疑问请随时联系，谢谢。"
	case protocol.AIWriteShorten:
		return aiPeriod(truncate(text, max(10, aiRunes(text)/2)))
	case protocol.AIWriteExpand:
		return aiPeriod(text) + "具体说明如下：一是明确时间和地点；二是明确负责人和分工；三是有问题及时沟通反馈。"
	case protocol.AIWriteTranslate:
		if req.TargetLang == protocol.AILangEN {
			return "(Stub translation, not produced by a model) " + text
		}
		return "（接口桩示例译文，不是模型翻译）" + text
	case protocol.AIWriteReply:
		out := fmt.Sprintf("收到。关于“%s”，我这边确认后尽快回复你。", truncate(strings.TrimSpace(last), 20))
		if text != "" {
			out += "\n" + text
		}
		return out
	}
	return fmt.Sprintf("各部门、各位同事：\n\n根据工作安排，现就“%s”有关事项通知如下：\n\n"+
		"一、请各部门高度重视，结合实际认真落实。\n\n二、执行中遇到问题，请及时与综合办公室联系。\n\n特此通知。",
		truncate(strings.TrimSpace(req.Instruction), 30))
}

// ---- 知识库 ----

// aiSpace 是知识库检索用的文件库空间：部门空间（部门及下级部门的人、部门管理员）、群空间（群成员）、个人空间（本人）。
type aiSpace struct {
	id      int64
	name    string
	deptID  int64
	convID  int64
	ownerID int64
}

// aiDoc 是知识库里的一个文件和它的索引状态。
type aiDoc struct {
	fileID     int64
	name       string
	spaceID    int64
	status     string
	skipReason string
	errMsg     string
	paras      []aiPara
	updatedAt  time.Time
}

type aiPara struct {
	page int
	text string
}

// aiSeedKB 装入示例空间和制度文件，文件同时登记进 s.files（用途 space），出处点开时能下载、预览。
func (s *Server) aiSeedKB(now time.Time) {
	st := aiSt(s)
	var deptIDs []int64
	for id := range s.depts {
		deptIDs = append(deptIDs, id)
	}
	slices.Sort(deptIDs)
	for _, id := range deptIDs {
		st.spaces = append(st.spaces, aiSpace{id: id, name: s.depts[id].name + "空间", deptID: id})
	}
	st.spaces = append(st.spaces, aiSpace{id: 12, name: "项目周会群空间", convID: 1101})
	for _, u := range s.sortedUsers() {
		st.spaces = append(st.spaces, aiSpace{id: u.id + 31, name: u.name + "的个人空间", ownerID: u.id})
	}

	at := now.Add(-2 * 24 * time.Hour).Truncate(time.Minute)
	add := func(id int64, name string, space, uploader int64, status, skip, errMsg string, paras ...aiPara) *aiDoc {
		d := &aiDoc{fileID: id, name: name, spaceID: space, status: status, skipReason: skip, errMsg: errMsg,
			paras: paras, updatedAt: at}
		st.docs = append(st.docs, d)
		var data []byte
		switch path.Ext(name) {
		case ".pdf":
			data = samplePDF("Knowledge base sample (stub)")
		case ".txt":
			for _, p := range paras {
				data = append(data, p.text+"\n"...)
			}
		case ".zip":
			data = []byte("PK\x05\x06" + strings.Repeat("\x00", 18))
		default:
			data = []byte("接口桩示例文件：" + name + "。这不是真正的 Office 文件，只用于联调知识库出处和预览。\n")
		}
		s.addFile(id, name, protocol.FilePurposeSpace, protocol.SenderUser, uploader, 0, space, data, at)
		return d
	}
	done, pending, failed, skipped := protocol.AIKBDone, protocol.AIKBPending, protocol.AIKBFailed, protocol.AIKBSkipped
	add(5601, "差旅费管理办法.pdf", 1, 41, done, "", "",
		aiPara{3, "第十二条 住宿费按职级和出差城市分档报销，超出标准的部分由个人承担，不能用其他费用抵充。"},
		aiPara{3, "第十三条 因会议统一安排住在指定酒店的，凭会议通知可按实际金额报销。"},
		aiPara{5, "第十八条 报销时须提交出差审批单、住宿发票及明细、行程单，出差结束后 30 日内办理。"})
	add(5602, "值班管理规定.docx", 1, 41, done, "", "",
		aiPara{1, "第三条 节假日值班由综合办公室统一排班，各部门于节前 3 个工作日报送值班表。"},
		aiPara{2, "第六条 值班人员须保持电话畅通，遇突发情况第一时间报告部门负责人和综合办公室。"})
	add(5603, "信息系统账号与密码管理规定.docx", 3, 21, done, "", "",
		aiPara{2, "第五条 密码长度不少于 8 位，须同时包含大小写字母和数字，不得与工号相同。"},
		aiPara{2, "第七条 连续输错密码 5 次，账号锁定 15 分钟；忘记密码由部门管理员或系统管理员重置。"},
		aiPara{4, "第十一条 员工离职当日，由部门管理员停用其账号。"})
	add(5604, "机房管理制度.pdf", 3, 17, done, "", "",
		aiPara{1, "第四条 进入机房须登记，外来人员由信息技术部人员全程陪同。"},
		aiPara{2, "第九条 机房温度保持在 18℃ 至 27℃，湿度保持在 40% 至 60%，每日巡检并记录。"})
	add(5605, "试点发布方案.docx", 12, 9, done, "", "",
		aiPara{1, "试点版本计划在 12 月 19 日（周六）20:00 至 22:00 发布，张伟负责回滚预案。"},
		aiPara{2, "发布当晚相关同事保持在线，发布后第二天上午 10 点前完成功能验证。"})
	add(5606, "网络拓扑说明.pdf", 3, 19, pending, "", "").updatedAt = now.Add(-3 * time.Minute)
	add(5607, "旧版报销单.xlsx", 4, 41, failed, "", "文件解析失败：表格格式无法识别",
		aiPara{1, "报销单须由经办人、部门负责人签字后提交综合办公室。"})
	add(5608, "机房照片.zip", 3, 17, skipped, protocol.AIKBSkipUnsupported, "")
	add(5609, "会议纪要扫描件.pdf", 4, 41, skipped, protocol.AIKBSkipNoText, "")
	add(5610, "供应商报价.xlsx", 4, 41, skipped, protocol.AIKBSkipEncrypted, "")
	add(5611, "个人备忘.txt", 40, 9, done, "", "", aiPara{0, "VPN 账号到期前一周，找网络与安全组续期。"})
}

// aiSpacesOf 返回 u 能打开、知识库会检索的空间。
func (s *Server) aiSpacesOf(u *user) []aiSpace {
	var out []aiSpace
	admin := s.adminDepts(u)
	for _, sp := range aiSt(s).spaces {
		ok := false
		switch {
		case sp.deptID != 0:
			ok = inDepts(u, s.subDepts(sp.deptID)) || slices.Contains(admin, sp.deptID)
		case sp.convID != 0:
			cv := s.convs[sp.convID]
			ok = cv != nil && cv.members[u.id] != nil
		default:
			ok = sp.ownerID == u.id
		}
		if ok {
			out = append(out, sp)
		}
	}
	return out
}

// aiKBResult 是一次知识库检索的结果和模板回答。
type aiKBResult struct {
	prompt  string
	answer  string
	kb      protocol.AIKBMeta
	sources []protocol.AISource
	noModel bool
}

// aiStopTerms 是不参与匹配的常见词。
var aiStopTerms = map[string]bool{"怎么": true, "什么": true, "如何": true, "是否": true, "可以": true, "哪些": true,
	"请问": true, "多少": true, "一下": true, "我们": true, "需要": true, "规定": true, "管理": true, "制度": true,
	"要求": true, "哪天": true, "时候": true, "有关": true}

// aiTerms 把问题切成检索词：汉字按相邻两字，字母和数字按整个词。
func aiTerms(q string) []string {
	var terms []string
	add := func(t string) {
		if !aiStopTerms[t] && !slices.Contains(terms, t) {
			terms = append(terms, t)
		}
	}
	var han, word []rune
	flush := func() {
		for i := 0; i+1 < len(han); i++ {
			add(string(han[i : i+2]))
		}
		if len(word) >= 2 {
			add(string(word))
		}
		han, word = nil, nil
	}
	for _, r := range strings.ToLower(q) {
		switch {
		case unicode.Is(unicode.Han, r):
			if len(word) > 0 {
				flush()
			}
			han = append(han, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if len(han) > 0 {
				flush()
			}
			word = append(word, r)
		default:
			flush()
		}
	}
	flush()
	return terms
}

func (s *Server) aiSpaceName(id int64) string {
	for _, sp := range aiSt(s).spaces {
		if sp.id == id {
			return sp.name
		}
	}
	return ""
}

// aiInDeptSpace 报告是不是部门空间；个人空间、群空间里的文件名不给系统管理员看。
func (s *Server) aiInDeptSpace(id int64) bool {
	return slices.ContainsFunc(aiSt(s).spaces, func(sp aiSpace) bool { return sp.id == id && sp.deptID != 0 })
}

// aiKBNotIndexed 是问这个文件时文件不在知识库里的错误。
func aiKBNotIndexed(d *aiDoc) *apiError {
	msg := map[string]string{
		protocol.AIKBPending: "这个文件还在进入知识库，请稍后再问",
		protocol.AIKBFailed:  "这个文件没能进入知识库，请联系管理员",
		protocol.AIKBSkipped: "这类文件不进入知识库，无法提问",
	}[d.status]
	details := map[string]any{"status": d.status}
	if d.skipReason != "" {
		details["skip_reason"] = d.skipReason
	}
	return fail(http.StatusConflict, protocol.CodeAIKBNotIndexed, msg, details)
}

// aiKBSearch 在 u 有权限的空间（或指定的空间、文件）里按关键词找最相关的 8 段，生成带出处的模板回答。
func (s *Server) aiKBSearch(u *user, question string, spaceIDs []int64, fileID int64) (*aiKBResult, *apiError) {
	st := aiSt(s)
	allowed := map[int64]bool{}
	for _, sp := range s.aiSpacesOf(u) {
		allowed[sp.id] = true
	}
	res := &aiKBResult{}
	scope := map[int64]bool{}
	var only *aiDoc
	switch {
	case fileID > 0:
		for _, d := range st.docs {
			if d.fileID == fileID && allowed[d.spaceID] {
				only = d
			}
		}
		if only == nil {
			return nil, notFoundMsg("文件不存在或你没有权限")
		}
		if only.status != protocol.AIKBDone {
			return nil, aiKBNotIndexed(only)
		}
		res.kb.FileID, res.kb.SpaceCount = fileID, 1
	case len(spaceIDs) > 0:
		for _, id := range spaceIDs {
			if !allowed[id] {
				return nil, notFoundMsg("空间不存在或你没有权限")
			}
			scope[id] = true
		}
		res.kb.SpaceIDs, res.kb.SpaceCount = slices.Clone(spaceIDs), len(scope)
	default:
		scope = allowed
		res.kb.SpaceCount = len(allowed)
	}

	type hit struct {
		d     *aiDoc
		p     aiPara
		score int
	}
	var hits []hit
	terms := aiTerms(question)
	for _, d := range st.docs {
		if d.status != protocol.AIKBDone || (only != nil && d != only) || (only == nil && !scope[d.spaceID]) {
			continue
		}
		for _, p := range d.paras {
			text := strings.ToLower(d.name + " " + p.text)
			score := 0
			for _, t := range terms {
				if strings.Contains(text, t) {
					score++
				}
			}
			if score > 0 {
				hits = append(hits, hit{d, p, score})
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	hits = hits[:min(aiKBTopK, len(hits))]

	var prompt strings.Builder
	prompt.WriteString(question + "\n")
	for i, h := range hits {
		fmt.Fprintf(&prompt, "[%d] %s 第 %d 页：%s\n", i+1, h.d.name, h.p.page, h.p.text)
	}
	res.prompt = prompt.String()
	if len(hits) == 0 {
		res.answer, res.noModel, res.kb.NoAnswer = "文件库里没有找到相关内容", true, true
		return res, nil
	}
	var b strings.Builder
	b.WriteString("根据文件库中的制度：\n\n")
	for i, h := range hits[:min(aiKBCite, len(hits))] {
		fmt.Fprintf(&b, "- %s [%d]\n", h.p.text, i+1)
		res.sources = append(res.sources, protocol.AISource{No: i + 1, FileID: h.d.fileID, FileName: h.d.name,
			SpaceID: h.d.spaceID, SpaceName: s.aiSpaceName(h.d.spaceID), Page: h.p.page,
			Snippet: "……" + truncate(h.p.text, aiSnippetMax-4) + "……"})
	}
	b.WriteString("\n（接口桩按关键词从示例制度文件里摘出的内容，不是模型的回答。）")
	res.answer = b.String()
	return res, nil
}

func (s *Server) aiHandleKBAsk(c *gin.Context) {
	var req protocol.AIKBAskRequest
	if !bindJSON(c, &req) {
		return
	}
	u := s.curUser(c)
	st := aiSt(s)
	fields := map[string]any{}
	switch {
	case strings.TrimSpace(req.Question) == "":
		fields["question"] = "required"
	case aiRunes(req.Question) > aiQuestionMax:
		fields["question"] = "too_long"
	}
	var cv *conv
	var ch *aiChat
	if req.ConvID != 0 {
		if cv, ch = s.aiOwnChat(req.ConvID, u.id); cv == nil {
			fields["conv_id"] = "not_ai_chat"
		}
		switch {
		case req.MsgID == "":
			fields["msg_id"] = "required"
		case !uuidV7.MatchString(req.MsgID):
			fields["msg_id"] = "invalid"
		}
		if req.FileID != 0 {
			fields["file_id"] = "not_with_conv_id"
		}
	} else if req.FileID == 0 {
		fields["file_id"] = "required"
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	if cv != nil {
		if ref, ok := s.msgByID[req.MsgID]; ok { // 重发同一提问：只写一次，任务也只建一个
			old := s.convs[ref.convID].msgs[ref.seq-1]
			if ref.convID != cv.id || old.SenderKind != protocol.SenderUser || old.SenderID != u.id {
				reply(c, 0, nil, conflictMsg("消息 ID 已被使用"))
				return
			}
			resp := protocol.AITaskStarted{Question: &old, State: protocol.AITaskDone}
			if t := st.tasks[st.byQuestion[req.MsgID]]; t != nil {
				resp.TaskID, resp.State, resp.QueuePos = t.id, t.state, t.queuePos
			}
			reply(c, http.StatusOK, resp, nil)
			return
		}
	}
	res, e := s.aiKBSearch(u, req.Question, req.SpaceIDs, req.FileID)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	plan, e := s.aiPrepare(u, protocol.AIFeatureKB, req.ModelID, res.prompt)
	if e != nil {
		aiReply(c, 0, nil, e)
		return
	}
	if cv == nil { // 问这个文件：只给发起的终端
		t := &aiTask{userID: u.id, deviceID: curSession(c).deviceID, feature: protocol.AIFeatureKB, noModel: res.noModel}
		kb := res.kb
		t.meta.KB, t.meta.Sources = &kb, res.sources
		reply(c, http.StatusOK, s.aiLaunch(t, plan, res.prompt, res.answer), nil)
		return
	}
	msg := s.newMsg(cv, u.id, protocol.MsgKindText, mustJSON(protocol.TextContent{Text: req.Question}))
	msg.ID = req.MsgID
	s.appendMsg(cv, msg, nil, nil)
	st.triggered[msg.ID] = true
	s.aiAutoTitle(cv, ch, req.Question)
	kb := res.kb
	resp := s.aiStartChat(u, cv, msg, plan, res.prompt, res.answer, &kb, res.sources, res.noModel)
	st.byQuestion[msg.ID] = resp.TaskID
	resp.Question = &msg
	reply(c, http.StatusOK, resp, nil)
}
