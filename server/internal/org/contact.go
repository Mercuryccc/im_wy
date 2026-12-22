package org

import (
	"crypto/sha256"
	"sort"
	"strconv"

	"im/server/internal/protocol"
)

// 资料字段的可见范围（docs/api/http/admin.md「GET /api/v1/admin/visibility/fields」）。
const (
	ScopeAll      = "all"       // 全员
	ScopeSameDept = "same_dept" // 仅本部门：与此人至少同属一个部门，不含上下级
	ScopeNobody   = "nobody"    // 不公开，只有本人可见
)

// restrictable 是可单独设可见范围的字段，也是 restricted 里的顺序。
var restrictable = []string{protocol.OrgFieldPhone, protocol.OrgFieldExtension, protocol.OrgFieldOffice}

// FieldScopes 是资料字段的可见范围设置。
type FieldScopes struct {
	// Default 是各字段的范围；没有的字段按 all。
	Default map[string]string
	// Overrides 是对个别人单独设的范围，优先于 Default：用户 ID → 字段 → 范围。
	Overrides map[int64]map[string]string
}

// scope 返回 target 的 field 对别人的可见范围。不认识的范围按“不公开”处理（最保守）。
func (f FieldScopes) scope(targetID int64, field string) string {
	sc := f.Default[field]
	if o, ok := f.Overrides[targetID][field]; ok {
		sc = o
	}
	switch sc {
	case "", ScopeAll:
		return ScopeAll
	case ScopeSameDept:
		return ScopeSameDept
	default:
		return ScopeNobody
	}
}

// digest 是设置的摘要，放进同步版本：设置变了，旧版本一律全量同步。
func (f FieldScopes) digest() []byte {
	h := sha256.New()
	write := func(id int64) {
		h.Write(strconv.AppendInt(nil, id, 10))
		h.Write([]byte{':'})
		for _, field := range restrictable {
			h.Write([]byte(field + "=" + f.scope(id, field) + ";"))
		}
	}
	write(0)
	ids := make([]int64, 0, len(f.Overrides))
	for id := range f.Overrides {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		write(id)
	}
	return h.Sum(nil)
}

// Contact 返回 viewer 看到的 target（调用方已确认 target 对 viewer 可见）：
// 已停用的只给工号、姓名、拼音和部门；不公开的字段去掉值并列进 restricted；本人看自己不过滤。
// 部门只列 viewer 看得到的。
func (v *View) Contact(target *User, scopes FieldScopes) protocol.OrgContact {
	py := v.s.pinyin[target.ID]
	c := protocol.OrgContact{
		ID: target.ID, Username: target.Username, DisplayName: target.DisplayName,
		Pinyin: py[0], PinyinInitials: py[1],
	}
	for _, m := range target.Depts {
		if v.depts[m.DeptID] {
			c.Depts = append(c.Depts, protocol.OrgMembership{DeptID: m.DeptID, Title: m.Title, Primary: m.Primary, Sort: m.Sort})
		}
	}
	if target.Disabled {
		c.Disabled = true
		return c
	}
	c.Phone, c.Extension, c.Office, c.Signature = target.Phone, target.Extension, target.Office, target.Signature
	c.AvatarVer = target.AvatarVer
	if target.ID == v.Viewer.ID {
		return c
	}
	for _, field := range restrictable {
		switch scopes.scope(target.ID, field) {
		case ScopeAll:
			continue
		case ScopeSameDept:
			if SharesDept(v.Viewer, target) {
				continue
			}
		}
		switch field {
		case protocol.OrgFieldPhone:
			c.Phone = ""
		case protocol.OrgFieldExtension:
			c.Extension = ""
		case protocol.OrgFieldOffice:
			c.Office = ""
		}
		c.Restricted = append(c.Restricted, field)
	}
	return c
}

// LimitedContact 是对 viewer 不可见、但同在某个会话里的人：只有 ID 和姓名。
func LimitedContact(target *User) protocol.OrgContact {
	return protocol.OrgContact{ID: target.ID, DisplayName: target.DisplayName, Limited: true}
}

// Dept 返回 viewer 看到的部门（不含 member_count 和 group_conv_id）。
// 部门领导只列 viewer 看得到的人：不借领导名单暴露被隐藏的人。
func (v *View) Dept(d *Dept) protocol.OrgDept {
	out := protocol.OrgDept{ID: d.ID, Name: d.Name, Sort: d.Sort}
	if d.ParentID != 0 {
		p := d.ParentID
		out.ParentID = &p
	}
	for _, id := range d.LeaderIDs {
		if v.users[id] {
			out.LeaderIDs = append(out.LeaderIDs, id)
		}
	}
	return out
}
