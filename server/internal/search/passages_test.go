package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"im/server/internal/db"
	"im/server/internal/es"
	"im/server/internal/file"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
	"im/server/internal/space"
)

// brief 是错误的“状态码 错误码 状态”，不是业务错误时为原文。
func brief(err error) string {
	var e *Error
	if !errors.As(err, &e) {
		return fmt.Sprint(err)
	}
	return strings.TrimSpace(fmt.Sprint(e.Status, " ", e.Body.Code, " ", e.Body.Details["status"], " ", e.Body.Details["skip_reason"]))
}

// oneBlind 是有一个人看不到任何文件的文件库；broken 时查不了。
type oneBlind struct {
	fakeFound
	blind  int64
	broken bool
}

func (f oneBlind) SearchScope(ctx context.Context, userID, spaceID int64) (*space.Scope, error) {
	if f.broken {
		return nil, errors.New("数据库断开了")
	}
	return f.fakeFound.SearchScope(ctx, userID, spaceID)
}

func (f oneBlind) SearchResults(ctx context.Context, userID, spaceID int64, ids []int64) (map[int64]space.Found, error) {
	if userID == f.blind {
		return nil, nil
	}
	return f.fakeFound.SearchResults(ctx, userID, spaceID, ids)
}

func TestKBScope(t *testing.T) {
	ctx := context.Background()
	e := &env{conn: mysqltest.New(t)}
	blob := file.BlobID{1}
	e.exec(t, "INSERT INTO blobs (id, size, dek_wrapped, thumb_status, created_at) VALUES (?, 1, 'x', 'none', ?)", blob[:], noticeT0)
	add := func(status, reason string) (entry, id int64) {
		entry = e.entry(t, 7, "/", "a.pdf", &blob)
		id = e.fileOf(t, entry)
		if status != "" {
			e.exec(t, `INSERT INTO ai_index_jobs (entry_id, space_id, file_id, version, status, skip_reason, queued_at, updated_at) VALUES (?, 7, ?, 1, ?, ?, ?, ?)`,
				entry, id, status, reason, t0, t0)
		}
		return entry, id
	}
	entry, done := add("done", "")
	_, pending := add("pending", "")
	_, failed := add("failed", "")
	_, skipped := add("skipped", "encrypted")
	_, fresh := add("", "")
	trashed, gone := add("done", "")
	e.exec(t, "UPDATE space_entries SET trash_id = id WHERE id = ?", trashed)
	newer, old := add("done", "")
	e.exec(t, "UPDATE space_entries SET file_id = ? WHERE id = ?", done, newer)

	s := NewService(e.conn, NewIndex(es.New("http://127.0.0.1:1", "", ""), ""), nil, nil)
	s.SetSpaces(fakeFound{fakeSpaces{1: {Spaces: []int64{7, 8, 9}, Folders: []int64{3}}}, db.New(e.conn)})
	for _, c := range []struct {
		name   string
		spaces []int64
		file   int64
		want   KBScope
		fail   string
	}{
		{"全部空间", nil, 0, KBScope{Spaces: []int64{7, 8, 9}}, ""},
		{"指定空间", []int64{9, 7, 9}, 0, KBScope{Spaces: []int64{9, 7}}, ""},
		{"没有权限的空间", []int64{7, 10}, 0, KBScope{}, "404 not_found <nil> <nil>"},
		{"文件", nil, done, KBScope{Entry: entry}, ""},
		{"解析中", nil, pending, KBScope{}, "409 ai_kb_not_indexed pending <nil>"},
		{"失败", nil, failed, KBScope{}, "409 ai_kb_not_indexed failed <nil>"},
		{"不入库", nil, skipped, KBScope{}, "409 ai_kb_not_indexed skipped encrypted"},
		{"还没排队", nil, fresh, KBScope{}, "409 ai_kb_not_indexed pending <nil>"},
		{"旧版本", nil, old, KBScope{}, "409 ai_kb_not_indexed skipped <nil>"},
		{"回收站里的", nil, gone, KBScope{}, "404 not_found <nil> <nil>"},
		{"没有的文件", nil, 99999, KBScope{}, "404 not_found <nil> <nil>"},
	} {
		got, err := s.KBScope(ctx, 1, c.spaces, c.file)
		if fmt.Sprint(got) != fmt.Sprint(c.want) || (err != nil || c.fail != "") && brief(err) != c.fail {
			t.Errorf("%s = %+v，%s", c.name, got, brief(err))
		}
	}
	if got, err := s.KBScope(ctx, 2, nil, 0); err != nil || len(got.Spaces) != 0 {
		t.Errorf("没有空间的人 = %+v，%v", got, err)
	}
	if got, err := s.KBScope(ctx, 2, nil, done); brief(err) != "404 not_found <nil> <nil>" {
		t.Errorf("看不到的文件 = %+v，%v", got, err)
	}
	// 1 号看不到这些文件时，不管是什么状态都说不存在，不露出状态；3 号只有共享给他的文件夹，单独问其中的文件可以
	scopes := fakeSpaces{1: {Spaces: []int64{7}}, 3: {Folders: []int64{3}}}
	s.SetSpaces(oneBlind{fakeFound: fakeFound{scopes, db.New(e.conn)}, blind: 1})
	for _, id := range []int64{done, pending, failed, skipped, fresh, old} {
		if got, err := s.KBScope(ctx, 1, nil, id); brief(err) != "404 not_found <nil> <nil>" || got.Entry != 0 {
			t.Errorf("没有权限的文件 %d = %+v，%v", id, got, err)
		}
	}
	if got, err := s.KBScope(ctx, 3, nil, 0); err != nil || len(got.Spaces) != 0 {
		t.Errorf("共享的文件夹不算在全部空间里 = %+v，%v", got, err)
	}
	if got, err := s.KBScope(ctx, 3, nil, done); err != nil || got.Entry != entry {
		t.Errorf("单独问共享文件夹里的文件 = %+v，%v", got, err)
	}
	one := []Passage{{Entry: entry, FileID: done}}
	for user, want := range map[int64]int{1: 0, 3: 1} {
		if left, err := s.StillVisible(ctx, user, KBScope{Entry: entry}, one); err != nil || len(left) != want {
			t.Errorf("%d 号复核后剩 %d 段，%v；权限收回了的要去掉", user, len(left), err)
		}
	}
	s.SetSpaces(oneBlind{broken: true})
	for _, ids := range [][]int64{nil, {7}} {
		if _, err := s.KBScope(ctx, 1, ids, 0); err == nil || brief(err) != "数据库断开了" {
			t.Errorf("查不了权限时 = %v", err)
		}
	}
	if got, err := s.Passages(ctx, 2, KBScope{}, "巡检"); err != nil || got != nil {
		t.Errorf("没有空间时不用查：%v，%v", got, err)
	}
	if _, err := s.Passages(ctx, 1, KBScope{Entry: entry}, "巡检"); brief(err) != "503 unavailable <nil> <nil>" {
		t.Errorf("连不上时 = %v", err)
	}
	if _, err := NewService(e.conn, nil, nil, nil).KBScope(ctx, 1, nil, 0); brief(err) != "503 unavailable <nil> <nil>" {
		t.Errorf("没接上时 = %v", err)
	}
}

// 用假的 Elasticsearch：查询带上范围，结果按 MySQL 复核、排序、取前 8 段。
func TestPassages(t *testing.T) {
	ctx := context.Background()
	e := &env{conn: mysqltest.New(t)}
	blob := file.BlobID{1}
	e.exec(t, "INSERT INTO blobs (id, size, dek_wrapped, thumb_status, created_at) VALUES (?, 1, 'x', 'none', ?)", blob[:], noticeT0)
	a, b := e.entry(t, 7, "/", "新名字.pdf", &blob), e.entry(t, 8, "/", "b.pdf", &blob)
	gone, moved, other := e.entry(t, 7, "/", "删了.pdf", &blob), e.entry(t, 7, "/", "换了版本.pdf", &blob), e.entry(t, 9, "/", "别的空间.pdf", &blob)
	e.exec(t, "UPDATE space_entries SET trash_id = id WHERE id = ?", gone)
	chunkHit := func(score float64, page int, text string) obj {
		return obj{"_score": score, "_source": obj{"page": page, "text": text}, "highlight": obj{"chunks.text": []string{text}}}
	}
	fileHit := func(score float64, entry, file int64, hits ...obj) obj {
		return obj{"_score": score, "_source": obj{"entry_id": entry, "file_id": file},
			"inner_hits": obj{"chunks": obj{"hits": obj{"max_score": hits[0]["_score"], "hits": hits}}}}
	}
	many := []obj{}
	for i := range 8 {
		many = append(many, chunkHit(2-float64(i)/10, i+1, fmt.Sprint("b", i+1)))
	}
	answer := obj{"hits": obj{"hits": []obj{
		fileHit(9, gone, e.fileOf(t, gone), chunkHit(9, 1, "删了")),
		fileHit(8, moved, 99999, chunkHit(8, 1, "旧版本")),
		fileHit(7, other, e.fileOf(t, other), chunkHit(7, 1, "别的空间")),
		fileHit(4, a, e.fileOf(t, a), chunkHit(3, 5, "a5"), chunkHit(0.5, 0, "a0")), // 文件名另加 1 分
		fileHit(2, b, e.fileOf(t, b), many...),
	}}}
	var asked struct {
		Query struct {
			Bool struct{ Filter obj }
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked.Query.Bool.Filter = nil
		_ = json.Unmarshal(body, &asked)
		_ = json.NewEncoder(w).Encode(answer)
	}))
	defer srv.Close()
	s := NewService(e.conn, NewIndex(es.New(srv.URL, "", ""), ""), nil, nil)
	s.SetSpaces(fakeFound{fakeSpaces{1: {}}, db.New(e.conn)})
	scope := KBScope{Spaces: []int64{7, 8}}
	list, err := s.Passages(ctx, 1, scope, "怎么巡检")
	var got []string
	for _, p := range list {
		got = append(got, fmt.Sprint(p.File, " ", p.Space, " ", p.Page, " ", p.Text))
	}
	want := []string{"新名字.pdf 空间7 5 a5", "b.pdf 空间8 1 b1", "b.pdf 空间8 2 b2", "b.pdf 空间8 3 b3", "b.pdf 空间8 4 b4", "b.pdf 空间8 5 b5", "新名字.pdf 空间7 0 a0", "b.pdf 空间8 6 b6"}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("检索 = %q，%v", got, err)
	}
	if f := fmt.Sprint(asked.Query.Bool.Filter); f != "map[terms:map[space_id:[7 8]]]" {
		t.Errorf("范围 = %s", f)
	}
	e.exec(t, "UPDATE space_entries SET trash_id = id WHERE id = ?", b)
	if left, err := s.StillVisible(ctx, 1, scope, list); err != nil || len(left) != 2 {
		t.Errorf("删掉 b 以后还剩 %d 段，%v", len(left), err)
	}
	if list, err = s.Passages(ctx, 1, KBScope{Entry: other}, "巡检"); err != nil || len(list) == 0 || list[0].Text != "别的空间" || fmt.Sprint(asked.Query.Bool.Filter) != fmt.Sprintf("map[term:map[entry_id:%d]]", other) {
		t.Errorf("只问一个文件 = %+v，%v", list, err)
	}
	answer["timed_out"] = true
	if _, err := s.Passages(ctx, 1, scope, "巡检"); brief(err) != "503 "+protocol.CodeUnavailable+" <nil> <nil>" {
		t.Errorf("没查完时 = %v", err)
	}
	answer["timed_out"], answer["_shards"] = false, obj{"total": 2, "failed": 1}
	if _, err := s.Passages(ctx, 1, scope, "巡检"); brief(err) != "503 "+protocol.CodeUnavailable+" <nil> <nil>" {
		t.Errorf("有分片失败时 = %v", err)
	}
}

func TestExcerpt(t *testing.T) {
	long := strings.Repeat("长", 200)
	for _, c := range []struct {
		text string
		best []string
		want string
	}{
		{"每周巡检一次。", nil, "每周巡检一次。"},
		{"总则。每周巡检一次。每月汇总。", []string{"每周巡检一次。"}, "……每周巡检一次。……"},
		{"总则。每周巡检一次。", []string{"每周巡检一次。"}, "……每周巡检一次。"},
		{long, []string{" "}, strings.Repeat("长", 116) + "……"},
		{"头" + long + "尾", []string{long}, "……" + strings.Repeat("长", 116) + "……"},
	} {
		if got := excerpt(c.text, c.best); got != c.want {
			t.Errorf("%.20s = %q", c.text, got)
		}
	}
}

// 真的 Elasticsearch：用虚构的制度文件和问法不一样的问题，看该找到的那一页在不在前三段。
func TestPassagesHitRate(t *testing.T) {
	e := newEnv(t)
	entries := map[string]int64{}
	for name, text := range map[string]string{
		"差旅费管理办法.pdf":     "第一章 总则。为规范出差管理，制定本办法。\f第二章 住宿费按职级和城市分档报销，超出标准的部分由个人承担。\f第三章 报销时提交出差审批单、住宿发票和行程单，应在返回后十五日内办理。\f",
		"机房管理制度.pdf":      "第一章 进入机房须登记，外来人员由值班员陪同。\f第二章 机房温度保持在十八到二十七摄氏度，湿度百分之四十到六十。\f第三章 消防设施每月检查一次，发现问题立即上报。\f",
		"请假与考勤规定.docx":    "第一章 年休假按工龄计算，满一年不满十年的五天。\f第二章 病假须提供医院证明，三天以内由部门负责人批准。\f第三章 迟到三次按旷工半天处理。\f",
		"信息系统账号管理规定.docx": "第一章 新员工入职当天由信息技术部门开通账号。\f第二章 密码不少于十位，每九十天更换一次，不得与他人共用。\f第三章 离职人员的账号当天停用。\f",
		"印章使用办法.pdf":      "第一章 使用公章须填写用印申请单，由分管领导批准。\f第二章 印章由综合办公室专人保管，不得带出单位。\f",
		"车辆使用说明.txt":      "公务用车提前一天在综合办公室预约，由驾驶员出车。油费凭票据每月结算。",
	} {
		blob := e.blob(t, name)
		entries[name] = e.entry(t, 7, "/", name, &blob)
		e.setText(t, blob, text)
	}
	if err := e.run(t); err != nil {
		t.Fatal(err)
	}
	e.x.refresh(t, kb)
	s := NewService(e.conn, e.x, e.store, nil)
	s.SetSpaces(fakeFound{fakeSpaces{1: {}}, db.New(e.conn)})
	ask := func(q string) []Passage {
		t.Helper()
		list, err := s.Passages(context.Background(), 1, KBScope{Spaces: []int64{7}}, q)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	hits, total := 0, 0
	for q, want := range map[string]string{
		"出差住宿费能报多少？": "差旅费管理办法.pdf 2", "住宿超标了怎么办": "差旅费管理办法.pdf 2", "报销要交哪些材料，发票要吗": "差旅费管理办法.pdf 3",
		"外来人员怎么进机房": "机房管理制度.pdf 1", "机房的温度和湿度是多少": "机房管理制度.pdf 2", "消防设施多久检查一次？": "机房管理制度.pdf 3",
		"年休假有几天": "请假与考勤规定.docx 1", "请病假需要什么证明": "请假与考勤规定.docx 2", "迟到会怎么处理": "请假与考勤规定.docx 3",
		"密码多久要更换": "信息系统账号管理规定.docx 2", "离职以后账号什么时候停用": "信息系统账号管理规定.docx 3", "公章谁批准才能用": "印章使用办法.pdf 1",
		"印章由谁保管": "印章使用办法.pdf 2", "公务用车怎么预约": "车辆使用说明.txt 0",
	} {
		total++
		list := ask(q)
		if slices.ContainsFunc(list[:min(3, len(list))], func(p Passage) bool { return fmt.Sprint(p.File, " ", p.Page) == want }) {
			hits++
			continue
		}
		t.Logf("没找到：%s，应为 %s，找到的 %+v", q, want, list)
	}
	if hits*10 < total*9 {
		t.Errorf("%d 个问题只找到 %d 个，应到九成", total, hits)
	}
	if list := ask("什么是的"); len(list) != 0 {
		t.Errorf("只有虚词的不该找到：%+v", list)
	}
	if list := ask("温度"); len(list) != 1 || !strings.Contains(list[0].Snippet, "温度") || list[0].Entry != entries["机房管理制度.pdf"] {
		t.Errorf("温度 = %+v", list)
	}
	// 删掉以后马上找不到，这时索引里还有；索引跟上以后，索引里也没有了。
	gone := entries["机房管理制度.pdf"]
	e.exec(t, "UPDATE space_entries SET trash_id = id WHERE id = ?", gone)
	if list := ask("温度"); len(list) != 0 || e.source(t, kb, entryKey(gone)) == nil {
		t.Errorf("删掉文件以后还找到 %+v", list)
	}
	e.entriesChanged(t, gone)
	if err := e.run(t); err != nil {
		t.Fatal(err)
	}
	e.x.refresh(t, kb)
	if d := e.source(t, kb, entryKey(gone)); d != nil {
		t.Errorf("索引里还有 %v", d)
	}
}
