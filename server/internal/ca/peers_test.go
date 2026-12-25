package ca

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// memOrg 是内存里的组织数据，每次改动把 Seq 加 1。
type memOrg struct {
	org.Store
	d org.Data
}

func (m *memOrg) State(context.Context) (org.State, error) { return m.d.State, nil }
func (m *memOrg) Load(context.Context) (*org.Data, error)  { d := m.d; return &d, nil }

// newPeersEnv 有 1～5 五个人；5 对别人都不可见。测试直接调用 round，不等定时器。
func newPeersEnv(t *testing.T) (*env, *memOrg) {
	e := newEnv(t)
	m := &memOrg{}
	for i := int64(1); i <= 5; i++ {
		m.d.Users = append(m.d.Users, org.User{ID: i, Username: fmt.Sprint(i), DisplayName: fmt.Sprint(i)})
	}
	m.d.Rules = []org.Rule{{ID: 1, Kind: org.RuleUserHidden, Enabled: true, HiddenUserIDs: []int64{5}}}
	m.d.State.Seq = 1
	e.svc = New(Config{Authority: e.svc.a, DB: e.db, Platforms: []string{protocol.PlatformWindows}, Gateway: e.gw,
		Org: org.NewCache(m).Snapshot, Now: func() time.Time { return e.now }})
	return e, m
}

func (e *env) connect(d Device, addrs ...string) {
	e.svc.Connected(context.Background(), gateway.Identity{UserID: d.UserID, DeviceID: d.DeviceID, Platform: d.Platform},
		protocol.WSAuthRequest{LanAddrs: addrs})
}

// round 算一轮，返回推送，写成“收到的终端: +新增 -删除”，按字典序；全量写成 =。吊销列表不算。
func (e *env) round() []string {
	e.t.Helper()
	if err := e.svc.peers.round(context.Background()); err != nil {
		e.t.Fatal(err)
	}
	var out []string
	for len(e.gw.pushed) > 0 {
		p := <-e.gw.pushed
		s := ""
		switch d := p.d.(type) {
		case protocol.CACRLEvent:
			continue
		case protocol.CARenewEvent:
			s = " " + d.Reason
		case protocol.P2PPeersPush:
			mark := " +"
			if d.Full {
				mark = " ="
			}
			var l []string
			for _, x := range d.Peers {
				l = append(l, mark+x.DeviceID)
			}
			for _, x := range d.Removed {
				l = append(l, " -"+x.DeviceID)
			}
			if d.Full && len(l) == 0 {
				l = []string{" ="}
			}
			slices.Sort(l)
			s = strings.Join(l, "")
		}
		for _, to := range p.to {
			out = append(out, to+":"+s)
		}
	}
	slices.Sort(out)
	return out
}

func (e *env) want(what string, want ...string) {
	e.t.Helper()
	if got := e.round(); !slices.Equal(got, want) {
		e.t.Errorf("%s：推了 %q，应该是 %q", what, got, want)
	}
}

func TestPeers(t *testing.T) {
	e, m := newPeersEnv(t)
	d1, d1b := e.login(1, "d1", protocol.PlatformWindows), e.login(1, "d1b", protocol.PlatformWindows)
	d2, d5 := e.login(2, "d2", protocol.PlatformWindows), e.login(5, "d5", protocol.PlatformWindows)
	web := e.login(3, "w3", protocol.PlatformWeb)
	for _, d := range []Device{d1, d1b, d2, d5} {
		e.issue(d)
	}
	e.gw.setOnline(d1, d2, web)
	e.connect(d1, "192.0.2.1")
	e.connect(d2) // 没有上报地址：收地址表，自己不在里面
	e.connect(web, "192.0.2.3")
	e.want("认证后推全量", "d1: =", "d2: =d1")
	e.want("没有变化")

	// 本人的另一台上线：两个人都收到。看不到的人不列出。
	e.gw.setOnline(d1, d1b, d2, d5, web)
	e.connect(d1b, "192.0.2.11")
	e.connect(d5, "192.0.2.5")
	e.want("上线", "d1: +d1b", "d1b: =d1", "d2: +d1b", "d5: =d1 =d1b")

	// 换证书、换地址推增量，原样重连不推给别人。
	e.issue(d1b)
	e.connect(d1b, "192.0.2.11")
	e.want("换了证书", "d1: +d1b", "d1b: =d1", "d2: +d1b", "d5: +d1b")
	e.connect(d1b, "192.0.2.11")
	e.want("原样重连", "d1b: =d1")
	e.connect(d1b, "192.0.2.12")
	e.want("换了地址", "d1: +d1b", "d1b: =d1", "d2: +d1b", "d5: +d1b")

	e.connect(d1b)
	e.want("这次没有上报地址", "d1: -d1b", "d1b: =d1", "d2: -d1b", "d5: -d1b")
	e.connect(d1b, "192.0.2.12")
	e.want("又上报了", "d1: +d1b", "d1b: =d1", "d2: +d1b", "d5: +d1b")

	// 与看不到的人同群后互相列出，移出后删掉。只同在部门群的不算。
	e.exec("INSERT INTO conversations (id, type, created_at, updated_at) VALUES (7, 'group', ?, ?), (8, 'direct', ?, ?)", e.now, e.now, e.now, e.now)
	e.exec("INSERT INTO conversations (id, type, dept_id, created_at, updated_at) VALUES (9, 'group', 1, ?, ?)", e.now, e.now)
	e.exec("INSERT INTO conversation_members (conv_id, user_id, joined_at) VALUES (9, 1, ?), (9, 2, ?), (9, 5, ?)", e.now, e.now, e.now)
	e.svc.GroupChanged(9)
	e.want("同在部门群")
	e.svc.peers.loadedAt = time.Time{} // 重启后、隔一段时间会重新读全部的群
	e.want("同在部门群，重新读过")
	e.exec("INSERT INTO conversation_members (conv_id, user_id, joined_at) VALUES (7, 2, ?), (7, 5, ?), (8, 1, ?), (8, 5, ?)", e.now, e.now, e.now, e.now)
	e.svc.GroupChanged(7)
	e.svc.GroupChanged(8) // 单聊不算
	e.want("加入同一个群", "d2: +d5")
	e.exec("UPDATE conversation_members SET status = 'removed' WHERE conv_id = 7 AND user_id = 5")
	e.svc.GroupChanged(7)
	e.want("移出群", "d2: -d5")

	// 可见性规则变化。
	m.d.Rules = nil
	m.d.State.Seq++
	e.want("规则停用", "d1: +d5", "d1b: +d5", "d2: +d5")
	m.d.Users = slices.Clone(m.d.Users)
	m.d.Users[4].Disabled = true
	m.d.State.Seq++
	e.want("账号停用", "d1: -d5", "d1b: -d5", "d2: -d5", "d5: -d1 -d1b")

	// 被下线：吊销证书，从别人的地址表里删掉。
	if _, err := e.accounts().ForceLogoutDevice(context.Background(), "d1b", protocol.WSKickAdmin); err != nil {
		t.Fatal(err)
	}
	e.gw.setOnline(d1, d2)
	e.want("被下线", "d1: -d1b", "d2: -d1b")

	// 证书 24 小时内到期时提醒在线的，每小时一次；过期后从地址表里去掉。
	e.now = t0.Add(deviceTTL - time.Hour)
	e.want("快到期", "d1: expiring", "d2: expiring")
	e.now = e.now.Add(30 * time.Minute)
	e.want("一小时内不重复")
	e.now = t0.Add(deviceTTL)
	e.want("到期", "d1: expiring", "d2: -d1", "d2: expiring")

	e.svc.issuer = make([]byte, 32)
	e.now = e.now.Add(time.Hour)
	e.want("设备 CA 换了", "d1: ca_rotated", "d2: ca_rotated")
}

func TestPeersFields(t *testing.T) {
	e, _ := newPeersEnv(t)
	d1, d2 := e.login(1, "d1", protocol.PlatformWindows), e.login(2, "d2", protocol.PlatformWindows)
	cert := e.issue(d2)
	e.gw.setOnline(d1, d2)
	e.svc.Connected(context.Background(), gateway.Identity{UserID: 2, DeviceID: "d2", Platform: protocol.PlatformWindows}, protocol.WSAuthRequest{
		LanAddrs: []string{"127.0.0.1", "169.254.1.1", "fe80::1", "192.0.2.2", "x", "192.0.2.2", "0.0.0.0", "224.0.0.1", "198.51.100.2"}, P2PPort: 70000})
	e.connect(d1)
	for len(e.gw.pushed) > 0 { // 吊销列表
		<-e.gw.pushed
	}
	if err := e.svc.peers.round(context.Background()); err != nil {
		t.Fatal(err)
	}
	for len(e.gw.pushed) > 0 {
		p := <-e.gw.pushed
		if d := p.d.(protocol.P2PPeersPush); p.to[0] == "d1" {
			x := d.Peers[0]
			if !slices.Equal(x.LANAddrs, []string{"192.0.2.2", "198.51.100.2"}) || x.P2PPort != 47100 || x.CertSerial != cert.Serial ||
				!x.CertNotAfter.Equal(cert.NotAfter) || !x.LastSeenAt.Equal(e.now) || x.Platform != protocol.PlatformWindows || d.Part != 1 || d.Parts != 1 {
				t.Errorf("地址表 = %+v", d)
			}
		}
	}
}

// 全量每帧最多 500 个；大单位里算一轮的时间记在日志里。
func TestPeersManyDevices(t *testing.T) {
	const users = 3000
	m := &memOrg{}
	for i := int64(1); i <= users; i++ {
		m.d.Users = append(m.d.Users, org.User{ID: i, DisplayName: "x"})
	}
	m.d.Rules = []org.Rule{{ID: 1, Kind: org.RuleUserHidden, Enabled: true, HiddenUserIDs: []int64{5}}}
	gw := &fakeGateway{pushed: make(chan push, 10)}
	at := t0
	a, _ := newAuthority(t, &at)
	s := New(Config{Authority: a, Platforms: []string{protocol.PlatformWindows}, Gateway: gw,
		Org: org.NewCache(m).Snapshot})
	p := s.peers
	snap, err := p.org(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p.snap = snap
	var changed []int
	for i := range users {
		id := fmt.Sprintf("d%d", i+1)
		p.refs = append(p.refs, ref{int64(i + 1), id})
		p.rows = append(p.rows, &protocol.P2PPeer{UserID: int64(i + 1), DeviceID: id, LANAddrs: []string{"192.0.2.2"}})
		changed = append(changed, i)
	}
	start := time.Now()
	for i := range users {
		v := &viewer{ref: p.refs[i]}
		if add, _ := p.diff(v, nil, changed); len(add) != users-2 && i != 4 {
			t.Fatalf("第 %d 个看得到 %d 个", i, len(add))
		}
	}
	t.Logf("%d 个终端互相全部重算一次：%v", users, time.Since(start))
	now := time.Now()
	add, _ := p.diff(&viewer{ref: ref{5, "d5"}}, nil, nil)
	p.pushFull("d5", p.list(add, nil, now), now)
	total := 0
	for i := range 6 {
		d := (<-gw.pushed).d.(protocol.P2PPeersPush)
		if !d.Full || d.Part != i+1 || d.Parts != 6 || len(d.Peers) > peersPerFrame {
			t.Errorf("第 %d 帧 = %d/%d，%d 个", i+1, d.Part, d.Parts, len(d.Peers))
		}
		total += len(d.Peers)
	}
	if total != users-1 {
		t.Errorf("一共 %d 个", total)
	}
}
