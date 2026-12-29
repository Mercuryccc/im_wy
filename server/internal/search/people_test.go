package search

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/es"
	"im/server/internal/org"
)

// fakeOrg 是内存里的组织数据。
type fakeOrg struct {
	mu sync.Mutex
	d  org.Data
}

func (f *fakeOrg) Snapshot(ctx context.Context) (*org.Snapshot, error) {
	return org.NewCache(orgStore{f}).Snapshot(ctx)
}

// orgStore 只实现快照要用的两个方法。
type orgStore struct{ f *fakeOrg }

func (s orgStore) State(context.Context) (org.State, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	return s.f.d.State, nil
}

func (s orgStore) Load(context.Context) (*org.Data, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	d := org.Data{State: s.f.d.State, Depts: slices.Clone(s.f.d.Depts), Users: slices.Clone(s.f.d.Users)}
	return &d, nil
}

func (orgStore) UpdateProfile(context.Context, int64, *string, *string, time.Time) error { return nil }

func (orgStore) SetAvatar(context.Context, int64, int64, time.Time) (int64, int64, error) {
	return 0, 0, nil
}

func testOrg() *fakeOrg {
	in := func(ids ...int64) (out []org.Membership) {
		for _, id := range ids {
			out = append(out, org.Membership{DeptID: id})
		}
		return out
	}
	return &fakeOrg{d: org.Data{State: org.State{Seq: 5},
		Depts: []org.Dept{{ID: 1, Name: "总部"}, {ID: 2, ParentID: 1, Name: "信息技术部"}, {ID: 3, ParentID: 2, Name: "运维组"}, {ID: 4, ParentID: 1, Name: "财务部"}},
		Users: []org.User{{ID: 11, Username: "E0011", DisplayName: "欧阳春晓", Depts: in(3)}, {ID: 12, Username: "E0012", DisplayName: "张晓春", Depts: in(4)},
			{ID: 13, Username: "E0111", DisplayName: "李娜", Disabled: true, Depts: in(2, 4)}}}}
}

func TestPeopleIndex(t *testing.T) {
	x := newIndex(t)
	src := testOrg()
	s := NewIndexer(nil, x, nil, src, nil)
	ctx := context.Background()
	if ids, err := x.People(ctx, "张", nil, 10); err != nil || len(ids) != 0 {
		t.Errorf("还没有索引时 = %v，%v", ids, err)
	}
	seq, err := s.syncPeople(ctx, -1, false)
	if err != nil || seq != 5 {
		t.Fatalf("同步 = %d，%v", seq, err)
	}
	x.refresh(t, people)
	find := func(q string, depts []int64, want ...int64) {
		t.Helper()
		if ids, err := x.People(ctx, q, depts, 10); err != nil || !slices.Equal(ids, want) {
			t.Errorf("找 %q（部门 %v）= %v，%v；应为 %v", q, depts, ids, err, want)
		}
	}
	find("欧阳春晓", nil, 11)
	find("张", nil, 12)
	find("ouyang", nil, 11)
	find("CHUNXIAO", nil, 11)
	find("zxc", nil, 12)
	find("e0011", nil, 11)
	find("011", nil, 11, 13) // 工号里包含
	find("运维组", nil, 11)
	find("财务 李娜", nil, 13) // 已停用的也能找到
	find("*", nil)
	find("  ", nil)
	find("e0", []int64{2}, 11, 13) // 部门含下级
	find("e0", []int64{}, []int64{}...)

	if got, err := s.syncPeople(ctx, seq, false); err != nil || got != seq {
		t.Errorf("没变时 = %d，%v", got, err)
	}
	src.mu.Lock()
	src.d.State.Seq, src.d.Depts[2].Name = 6, "网络组"
	src.mu.Unlock()
	if _, err := s.syncPeople(ctx, seq, false); err != nil {
		t.Fatal(err)
	}
	x.refresh(t, people)
	find("网络组", nil, 11)
	find("运维组", nil)
}

// 词再多也只看不重复的前 10 个。
func TestPeopleWords(t *testing.T) {
	var sent struct {
		Query struct {
			Bool struct{ Must []json.RawMessage }
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&sent)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"hits":{"hits":[]}}`))
	}))
	defer srv.Close()
	x := NewIndex(es.New(srv.URL, "", ""), "")
	many := ""
	for i := range 1000 {
		many += fmt.Sprintf("w%d ", i)
	}
	for q, want := range map[string]int{many: 10, strings.Repeat("a ", 1000): 1, "王 强 王": 2} {
		if _, err := x.People(t.Context(), q, nil, 10); err != nil || len(sent.Query.Bool.Must) != want {
			t.Errorf("%.20s… 发出 %d 个条件 %v，应为 %d", q, len(sent.Query.Bool.Must), err, want)
		}
		sent.Query.Bool.Must = nil
	}
}

func TestPeopleDocuments(t *testing.T) {
	s := NewIndexer(nil, nil, nil, testOrg(), nil)
	docs, more, err := s.allPeople()(context.Background())
	if err != nil || !more || len(docs) != 3 || docs[0].id != "11" || docs[0].version != 6 {
		t.Fatalf("人员文档 = %+v，%v", docs, err)
	}
	b := docs[0].body.(obj)
	if b["pinyin"] != "ouyangchunxiao" || b["initials"] != "oycx" || b["username"] != "e0011" || !slices.Equal(b["dept_ids"].([]int64), []int64{3, 2, 1}) {
		t.Errorf("文档 = %v", b)
	}
	if docs, more, err := NewIndexer(nil, nil, nil, nil, nil).allPeople()(context.Background()); len(docs) != 0 || more || err != nil {
		t.Errorf("没有组织数据时 = %v，%v，%v", docs, more, err)
	}
}
