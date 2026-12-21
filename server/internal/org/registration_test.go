package org

import (
	"context"
	"reflect"
	"testing"

	"im/server/internal/auth"
	"im/server/internal/protocol"
)

var _ auth.Departments = Departments{}

// 验收：注册页的部门列表里没有设了隔离的部门（含下级）；没人的部门照常列出；未启用的规则不算。
func TestRegistrationDepts(t *testing.T) {
	d := testData()
	d.Depts = append(d.Depts, Dept{ID: 51, ParentID: 5, Name: "纪检一室"})
	svc := New(Config{Store: &fakeStore{data: d}})
	got, err := svc.Departments().ForRegistration(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p := func(id int64) *int64 { return &id }
	want := []protocol.AuthRegisterDept{
		{ID: 1, Name: "本单位"},
		{ID: 2, Name: "办公室", ParentID: p(1)},
		{ID: 3, Name: "信息技术部", ParentID: p(1)},
		{ID: 31, Name: "网络组", ParentID: p(3)},
		{ID: 32, Name: "运维组", ParentID: p(3)},
		{ID: 6, Name: "空部门", ParentID: p(1)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ForRegistration = %+v", got)
	}

	names, err := svc.Departments().Names(context.Background(), []int64{1, 4, 7, 99})
	if err != nil || !reflect.DeepEqual(names, map[int64]string{1: "本单位", 4: "财务部"}) {
		t.Errorf("Names = %v, %v", names, err)
	}

	// 没有部门时是空列表，不是 null。
	empty := New(Config{Store: &fakeStore{data: &Data{}}})
	if got, err := empty.Departments().ForRegistration(context.Background()); err != nil || got == nil || len(got) != 0 {
		t.Errorf("没有部门 = %#v, %v", got, err)
	}
}
