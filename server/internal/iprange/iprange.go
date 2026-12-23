// Package iprange 解析和匹配 IP 名单里的条目：单个地址或 CIDR 网段。
// 保存名单和判断来源地址都用这里的 Parse，免得存得进去的写法用的时候不认。
package iprange

import (
	"net/netip"
	"strings"
)

// Parse 解析一条，结果是规范的网段：主机位清零，单个地址当成只有一个地址的网段，
// IPv4 映射的 IPv6 写法（::ffff:10.0.0.0/104）换成 IPv4（10.0.0.0/8），因为比较时来源地址都换成了 IPv4。
// 不认的写法返回 false：前缀长度带前导 0、地址带网卡名、映射写法的前缀短于 96 位（IPv4 部分之外还有别的地址）。
func Parse(entry string) (netip.Prefix, bool) {
	entry = strings.TrimSpace(entry)
	if !strings.Contains(entry, "/") {
		addr, err := netip.ParseAddr(entry)
		if err != nil || addr.Zone() != "" {
			return netip.Prefix{}, false
		}
		addr = addr.Unmap()
		return netip.PrefixFrom(addr, addr.BitLen()), true
	}
	p, err := netip.ParsePrefix(entry)
	if err != nil {
		return netip.Prefix{}, false
	}
	if p.Addr().Is4In6() {
		if p.Bits() < 96 {
			return netip.Prefix{}, false
		}
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
	}
	return p.Masked(), true
}

// Format 是保存用的写法：只有一个地址的网段写成地址。
func Format(p netip.Prefix) string {
	if p.IsSingleIP() {
		return p.Addr().String()
	}
	return p.String()
}

// Clean 把名单换成保存用的写法，换完一样的只留第一条；有不认的写法时 ok 为 false。out 不会是 nil。
func Clean(entries []string) (out []string, ok bool) {
	out, ok = []string{}, true
	seen := map[netip.Prefix]bool{}
	for _, e := range entries {
		p, valid := Parse(e)
		if !valid {
			ok = false
			continue
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, Format(p))
		}
	}
	return out, ok
}

// Contains 判断来源地址 ip 是否在名单里；不认的条目不匹配任何地址。
func Contains(entries []string, ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap().WithZone("")
	for _, e := range entries {
		if p, ok := Parse(e); ok && p.Contains(addr) {
			return true
		}
	}
	return false
}
