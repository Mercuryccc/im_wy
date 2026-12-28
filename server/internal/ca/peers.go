package ca

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"im/server/internal/db"
	"im/server/internal/gateway"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

const (
	peersPerFrame  = 500
	peersInterval  = 2 * time.Second     // 两轮之间的最小间隔，间隔内的变化合在一帧
	peersCheck     = time.Minute         // 没有通知也算一轮：证书到期、续期提醒、漏掉的通知
	groupsReload   = 5 * time.Minute     // 多久重新读一次全部群成员，补上漏掉的通知
	renewBefore    = 24 * time.Hour      // 证书多久内到期时提醒续期
	renewInterval  = time.Hour           // 同一终端两次提醒的最小间隔
	forgetCert     = 30 * 24 * time.Hour // 证书过期这么久的终端不再读出来
	defaultP2PPort = 47100
)

// ref 标识地址表里的一个终端。
type ref struct {
	user   int64
	device string
}

// peers 给在线的参与降级的终端推地址表（docs/api/offline.md「地址表 p2p.peers」）：认证成功后推全量，之后推差异。
//
// 除了 mu 保护的通知，其余字段都只在 run 的协程里用，所以同一终端收到的全量和增量顺序不会乱。
// 每个终端推过哪些人用位图记（全部终端各占一位），内容有变化的终端每轮都重新推给看得到它的人，不用记内容。
type peers struct {
	s   *Service
	org func(context.Context) (*org.Snapshot, error)

	wake   chan struct{}
	mu     sync.Mutex
	joined map[string]gateway.Identity // 刚认证、还没推全量的终端
	convs  map[int64]bool              // 成员有变化的群

	slots    map[ref]int // 终端 → 位图里的位置，只增不减
	refs     []ref
	rows     []*protocol.P2PPeer // 按位置；nil 表示现在不在地址表里
	viewers  map[string]*viewer
	snap     *org.Snapshot
	groups   map[int64][]int64 // 群 → 在会话中的成员
	convsOf  map[int64][]int64 // 用户 → 所在的群，按 ID
	loadedAt time.Time         // 最近一次读全部群成员的时间
	reminded map[string]time.Time
}

type viewer struct {
	ref
	sent []uint64
}

func (v *viewer) has(i int) bool { return i/64 < len(v.sent) && v.sent[i/64]&(1<<(i%64)) != 0 }

func (v *viewer) set(i int, on bool) {
	for i/64 >= len(v.sent) {
		v.sent = append(v.sent, 0)
	}
	if on {
		v.sent[i/64] |= 1 << (i % 64)
	} else {
		v.sent[i/64] &^= 1 << (i % 64)
	}
}

func newPeers(s *Service, snapshot func(context.Context) (*org.Snapshot, error)) *peers {
	return &peers{s: s, org: snapshot, wake: make(chan struct{}, 1), joined: map[string]gateway.Identity{}, convs: map[int64]bool{},
		slots: map[ref]int{}, viewers: map[string]*viewer{}, groups: map[int64][]int64{}, reminded: map[string]time.Time{}}
}

// changed 让 run 尽快重算一轮。
func (p *peers) changed() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *peers) connected(id gateway.Identity) {
	p.mu.Lock()
	p.joined[id.DeviceID] = id
	p.mu.Unlock()
	p.changed()
}

func (p *peers) groupChanged(convID int64) {
	p.mu.Lock()
	p.convs[convID] = true
	p.mu.Unlock()
	p.changed()
}

func (p *peers) run(ctx context.Context) {
	t := time.NewTicker(peersCheck)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-p.wake:
		}
		if err := p.round(ctx); err != nil && ctx.Err() == nil {
			p.s.log.ErrorContext(ctx, "更新地址表失败，稍后再试", "err", err)
			p.changed()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(peersInterval):
		}
	}
}

// round 重读终端、组织和群，把变化推给在线终端。
func (p *peers) round(ctx context.Context) (err error) {
	p.mu.Lock()
	joined, convs := p.joined, p.convs
	p.joined, p.convs = map[string]gateway.Identity{}, map[int64]bool{}
	p.mu.Unlock()
	defer func() {
		if err != nil { // 没做成的留到下一轮；其间新来的通知优先
			p.mu.Lock()
			maps.Copy(joined, p.joined)
			maps.Copy(convs, p.convs)
			p.joined, p.convs = joined, convs
			p.mu.Unlock()
		}
	}()
	snap, err := p.org(ctx)
	if err != nil {
		return err
	}
	now := p.s.now()
	rows, err := p.s.q.ListP2PDevices(ctx, db.ListP2PDevicesParams{Platforms: slices.Collect(maps.Keys(p.s.platforms)),
		ExpiresAfter: nullTime(now.Add(-forgetCert))})
	if err != nil {
		return err
	}
	groups, err := p.loadGroups(ctx, now, convs)
	if err != nil {
		return err
	}
	// 从这里起不再出错。
	online := map[string]bool{}
	for _, d := range p.s.onlineP2P() {
		online[d.DeviceID] = true
	}
	regrouped := p.applyGroups(groups)
	changed := p.applyRows(rows, now)
	all := snap != p.snap
	p.snap = snap
	p.remind(rows, joined, online, now)

	maps.DeleteFunc(p.viewers, func(id string, _ *viewer) bool { return !online[id] })
	batches := map[string]*batch{}
	for id, v := range p.viewers {
		if _, ok := joined[id]; ok {
			continue // 重新连上来的，下面推全量
		}
		slots := changed
		if all || regrouped[v.user] {
			slots = nil
		}
		if add, del := p.diff(v, slots, changed); len(add)+len(del) > 0 {
			key := fmt.Sprint(add, del)
			if batches[key] == nil {
				batches[key] = &batch{add: add, del: del}
			}
			batches[key].to = append(batches[key].to, id)
		}
	}
	for _, b := range batches {
		d := protocol.P2PPeersPush{Peers: p.list(b.add, online, now), GeneratedAt: now.UTC()}
		for _, i := range b.del {
			d.Removed = append(d.Removed, protocol.P2PPeerRef{UserID: p.refs[i].user, DeviceID: p.refs[i].device})
		}
		p.s.gw.PushDevices(b.to, protocol.FrameP2PPeers, d)
	}
	for id, d := range joined {
		if online[id] {
			v := &viewer{ref: ref{d.UserID, id}}
			p.viewers[id] = v
			add, _ := p.diff(v, nil, nil)
			p.pushFull(id, p.list(add, online, now), now)
		}
	}
	return nil
}

// batch 是要推给同一批终端的同样的增量。
type batch struct {
	add, del []int
	to       []string
}

func (p *peers) pushFull(id string, list []protocol.P2PPeer, now time.Time) {
	parts := max(1, (len(list)+peersPerFrame-1)/peersPerFrame)
	for i := range parts {
		part := list[i*peersPerFrame : min(len(list), (i+1)*peersPerFrame)]
		p.s.gw.PushDevices([]string{id}, protocol.FrameP2PPeers,
			protocol.P2PPeersPush{Full: true, Part: i + 1, Parts: parts, Peers: part, GeneratedAt: now.UTC()})
	}
}

// diff 重算 v 看得到 slots 里的哪些终端（nil 表示全部），记下来，返回要新增或覆盖的和要删除的；changed 是内容有变化的，升序。
func (p *peers) diff(v *viewer, slots, changed []int) (add, del []int) {
	check := func(i int) {
		had, want := v.has(i), p.visible(v, i)
		if had != want {
			v.set(i, want)
		}
		if want && (!had || len(changed) > 0 && contains(changed, i)) {
			add = append(add, i)
		} else if had && !want {
			del = append(del, i)
		}
	}
	if slots != nil {
		for _, i := range slots {
			check(i)
		}
		return add, del
	}
	for i := range p.rows {
		check(i)
	}
	return add, del
}

func contains(sorted []int, i int) bool {
	_, ok := slices.BinarySearch(sorted, i)
	return ok
}

// visible 是 v 的地址表里有没有位置 i 的终端：本人的其他终端、看得到的联系人的、同在一个普通群的人的（部门群不算）。
func (p *peers) visible(v *viewer, i int) bool {
	r := p.refs[i]
	if p.rows[i] == nil || r.device == v.device || !p.snap.Active(r.user) || !p.snap.Active(v.user) {
		return false
	}
	return r.user == v.user || p.snap.Sees(v.user, r.user) || p.shareGroup(v.user, r.user)
}

func (p *peers) shareGroup(a, b int64) bool {
	x, y := p.convsOf[a], p.convsOf[b]
	for len(x) > 0 && len(y) > 0 {
		switch {
		case x[0] == y[0]:
			return true
		case x[0] < y[0]:
			x = x[1:]
		default:
			y = y[1:]
		}
	}
	return false
}

// list 按位置取出终端；在线终端的最近在线时间是现在。
func (p *peers) list(slots []int, online map[string]bool, now time.Time) []protocol.P2PPeer {
	out := make([]protocol.P2PPeer, 0, len(slots))
	for _, i := range slots {
		d := *p.rows[i]
		if online[d.DeviceID] {
			d.LastSeenAt = now.UTC()
		}
		out = append(out, d)
	}
	return out
}

// applyRows 换上新读出的终端，返回内容有变化（含新增和消失）的位置，升序。
// 只有证书没过期、上报过局域网地址的进地址表。最近在线时间变了不算变化。
func (p *peers) applyRows(rows []db.ListP2PDevicesRow, now time.Time) []int {
	next := make([]*protocol.P2PPeer, len(p.refs), len(p.refs)+16)
	for _, r := range rows {
		var addrs []string
		if json.Unmarshal(r.LanAddrs, &addrs) != nil || len(addrs) == 0 || !r.NotAfter.After(now) {
			continue
		}
		k := ref{r.UserID, r.ID}
		i, ok := p.slots[k]
		if !ok {
			i = len(p.refs)
			p.slots[k], p.refs, next = i, append(p.refs, k), append(next, nil)
		}
		next[i] = &protocol.P2PPeer{UserID: r.UserID, DeviceID: r.ID, Platform: r.Platform, LANAddrs: addrs, P2PPort: int(r.P2pPort),
			CertSerial: r.Serial, CertNotAfter: r.NotAfter.UTC(), LastSeenAt: r.LastSeenAt.Time.UTC()}
	}
	changed := []int{}
	for i, n := range next {
		var o *protocol.P2PPeer
		if i < len(p.rows) {
			o = p.rows[i]
		}
		if (o == nil) != (n == nil) || o != nil && (o.CertSerial != n.CertSerial || o.P2PPort != n.P2PPort || !slices.Equal(o.LANAddrs, n.LANAddrs)) {
			changed = append(changed, i)
		}
	}
	p.rows = next
	return changed
}

// loadGroups 读有变化的群的成员，隔一段时间读全部的；没有要读的返回 nil。读全部时，已经没有成员的群值为 nil。
func (p *peers) loadGroups(ctx context.Context, now time.Time, convs map[int64]bool) (map[int64][]int64, error) {
	out := map[int64][]int64{}
	if p.loadedAt.IsZero() || now.Sub(p.loadedAt) >= groupsReload {
		rows, err := p.s.q.ListGroupMembers(ctx)
		if err != nil {
			return nil, err
		}
		for id := range p.groups {
			out[id] = nil
		}
		for _, r := range rows {
			out[r.ConvID] = append(out[r.ConvID], r.UserID)
		}
		p.loadedAt = now
		return out, nil
	}
	if len(convs) == 0 {
		return nil, nil
	}
	ids := slices.Collect(maps.Keys(convs))
	rows, err := p.s.q.ListMembersOfGroups(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		out[id] = nil
	}
	for _, r := range rows {
		out[r.ConvID] = append(out[r.ConvID], r.UserID)
	}
	return out, nil
}

// applyGroups 换上读出的群成员，返回范围可能有变化的用户：有变化的群原来和现在的全部成员。
func (p *peers) applyGroups(groups map[int64][]int64) map[int64]bool {
	users := map[int64]bool{}
	for id, members := range groups {
		if slices.Equal(p.groups[id], members) {
			continue
		}
		for _, u := range slices.Concat(p.groups[id], members) {
			users[u] = true
		}
		if members == nil {
			delete(p.groups, id)
		} else {
			p.groups[id] = members
		}
	}
	if len(users) > 0 {
		p.convsOf = map[int64][]int64{}
		for _, id := range slices.Sorted(maps.Keys(p.groups)) {
			for _, u := range p.groups[id] {
				p.convsOf[u] = append(p.convsOf[u], id)
			}
		}
	}
	return users
}

// remind 给证书快到期或设备 CA 已更换的在线终端推 ca_renew，同一终端每小时最多一次，重新连接后再提醒。
func (p *peers) remind(rows []db.ListP2PDevicesRow, joined map[string]gateway.Identity, online map[string]bool, now time.Time) {
	maps.DeleteFunc(p.reminded, func(id string, _ time.Time) bool { _, again := joined[id]; return again || !online[id] })
	for _, r := range rows {
		reason := ""
		if !bytes.Equal(r.Issuer, p.s.issuer) {
			reason = protocol.CARenewCARotated
		} else if r.NotAfter.Sub(now) < renewBefore {
			reason = protocol.CARenewExpiring
		}
		if at, ok := p.reminded[r.ID]; reason == "" || !online[r.ID] || ok && now.Sub(at) < renewInterval {
			continue
		}
		p.reminded[r.ID] = now
		p.s.gw.PushDevices([]string{r.ID}, protocol.FrameEventPush, protocol.CARenewEvent{Kind: protocol.EventCARenew, Reason: reason})
	}
}
