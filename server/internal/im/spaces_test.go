package im

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"im/server/internal/protocol"
)

type fakeSpaces struct{ got []string }

func (f *fakeSpaces) GroupChanged(_ context.Context, convID int64, users []int64) {
	slices.Sort(users)
	f.got = append(f.got, fmt.Sprint(convID, users))
}

// 群里的变化只在影响群空间时通知文件库，只通知有变化的人。
func TestGroupChangesReachSpaces(t *testing.T) {
	e := newSendEnv(t)
	f := &fakeSpaces{}
	e.svc.spaces = f
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2, 3)
	name, notice := "新群名", "公告"
	for _, c := range []struct {
		what string
		do   func() error
		want string
	}{
		{"改公告", func() error {
			_, err := e.svc.UpdateGroup(ctx, 1, g, protocol.ConvUpdateRequest{Notice: &notice})
			return err
		}, ""},
		{"设群管理员", func() error { return e.svc.SetAdmin(ctx, 1, g, 2, true) }, ""},
		{"改名", func() error {
			_, err := e.svc.UpdateGroup(ctx, 1, g, protocol.ConvUpdateRequest{Name: &name})
			return err
		}, "[1 2 3]"},
		{"加人", func() error {
			_, err := e.svc.AddMembers(ctx, 1, g, protocol.ConvAddMembersRequest{UserIDs: []int64{3, 5, 6}})
			return err
		}, "[5 6]"},
		{"移人", func() error { return e.svc.RemoveMember(ctx, 1, g, 5) }, "[5]"},
		{"退群", func() error { return e.svc.Leave(ctx, 6, g) }, "[6]"},
		{"转让", func() error { return e.svc.TransferOwner(ctx, 1, g, protocol.ConvTransferOwnerRequest{UserID: 3}) }, "[1 3]"},
		{"停用时转让", func() error { _, err := e.svc.TransferOwnedGroups(ctx, 3); return err }, "[2]"},
		{"解散", func() error { return e.svc.Dissolve(ctx, 2, g) }, "[1 2 3]"},
	} {
		f.got = nil
		if err := c.do(); err != nil {
			t.Fatalf("%s：%v", c.what, err)
		}
		want := []string{}
		if c.want != "" {
			want = []string{fmt.Sprintf("%d %s", g, c.want)}
		}
		if !slices.Equal(f.got, want) {
			t.Errorf("%s：%v，应为 %v", c.what, f.got, want)
		}
	}
}
