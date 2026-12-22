package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// 权限条件覆盖且只覆盖本人所在的会话；中途加入的带上入群时的序号。
func TestPermission(t *testing.T) {
	w := NewWorld(100_000)
	for user := 1; user <= numUsers; user++ {
		var q struct {
			Bool struct {
				Should []struct {
					Terms struct {
						ConvID []int `json:"conv_id"`
					}
					Bool struct{ Filter []json.RawMessage }
				}
			}
		}
		b, _ := json.Marshal(w.permission(user, 0))
		if err := json.Unmarshal(b, &q); err != nil {
			t.Fatal(err)
		}
		full, partial := 0, 0
		for _, s := range q.Bool.Should {
			for _, c := range s.Terms.ConvID {
				full++
				if !w.visible(user, c, 1) {
					t.Fatalf("用户 %d 不该看到会话 %d 的开头", user, c)
				}
			}
			if len(s.Bool.Filter) == 2 {
				partial++
			}
		}
		if full+partial != len(w.convsOf[user]) || full == 0 {
			t.Fatalf("用户 %d 有 %d 个会话，条件里是 %d + %d 个", user, len(w.convsOf[user]), full, partial)
		}
	}
	if w.visible(1, 1, w.convsOf[1][0].joined) || !w.visible(1, 1, w.Total+1) {
		t.Error("全员群的可见范围不对")
	}
}

func TestRandomQuery(t *testing.T) {
	w := NewWorld(100_000)
	for i := range 900 {
		r := rng(saltQuery, uint64(i))
		kind := kinds[i%len(kinds)]
		if q := randomQuery(r, w, kind); strings.TrimSpace(q) == "" || len([]rune(q)) > 100 {
			t.Errorf("%s 的查询词不对：%q", kind, q)
		}
	}
}

func TestQuantile(t *testing.T) {
	d := make([]time.Duration, 100)
	for i := range d {
		d[99-i] = time.Duration(i + 1)
	}
	if quantile(d, .5) != 51 || quantile(d, .95) != 96 || quantile(d, 1) != 100 || quantile(nil, .5) != 0 {
		t.Errorf("分位数不对：%d %d %d", quantile(d, .5), quantile(d, .95), quantile(d, 1))
	}
}
