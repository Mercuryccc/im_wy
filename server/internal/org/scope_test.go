package org

import (
	"slices"
	"testing"
)

func TestScope(t *testing.T) {
	s := newSnapshot(testData())
	for _, c := range []struct {
		name      string
		got, want []int64
	}{
		{"上级", s.Ancestors(31), []int64{31, 3, 1}},
		{"已删除的部门没有上级", s.Ancestors(7), nil},
		{"下级", s.Subtree(3), []int64{3, 31, 32}},
		{"已删除的部门没有下级", s.Subtree(7), nil},
		{"部门树", s.LiveDepts(), []int64{1, 2, 3, 31, 32, 4, 5, 6}},
		{"所在部门含上级", s.DeptsOf(22), []int64{31, 3, 1, 4}},
		{"没有这个人", s.DeptsOf(999), nil},
		{"部门里的人含下级", s.ActiveIn(3), []int64{20, 21, 22}},
		{"不含停用的", s.ActiveIn(5), []int64{40}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s：%v，应为 %v", c.name, c.got, c.want)
		}
	}
	if d, ok := s.Dept(7); !ok || !d.Deleted || s.Live(7) || !s.Live(3) || s.Active(41) || !s.Active(40) || s.Active(999) {
		t.Error("Dept、Live、Active 不对")
	}
}

func TestActiveUsers(t *testing.T) {
	s := newSnapshot(&Data{Users: []User{{ID: 3}, {ID: 1}, {ID: 2, Disabled: true}}})
	if got := s.ActiveUsers(); !slices.Equal(got, []int64{1, 3}) {
		t.Errorf("ActiveUsers = %v", got)
	}
}
