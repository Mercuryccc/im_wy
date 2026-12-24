package ca

import (
	"crypto/x509"
	"net"
	"net/http"
	"slices"
	"strings"
)

// Address 返回服务器地址（https://主机名[:端口]），写进发给别人的卡片里：取请求 r 用的地址。
// 请求头里的主机名由客户端自己填，不在服务器证书里的不用，换成证书里的第一个，免得拿它冒充。没有用 HTTPS 时（本机开发）照请求里的写。
func (a *Authority) Address(r *http.Request) string {
	if r.TLS == nil {
		return "http://" + r.Host
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		host, port = strings.Trim(r.Host, "[]"), ""
	}
	if hosts := hostsOf(a.server.Load().Leaf); !slices.ContainsFunc(hosts, func(h string) bool { return strings.EqualFold(h, host) }) {
		host, port = hosts[0], ""
	}
	return address(host, port)
}

// PublicAddress 返回服务器地址，没有请求可以参照时用：证书里的第一个主机名，加上 HTTPS 监听的端口。
func (a *Authority) PublicAddress(httpsAddr string) string {
	return publicAddress(a.server.Load().Leaf, httpsAddr)
}

func publicAddress(server *x509.Certificate, httpsAddr string) string {
	_, port, _ := net.SplitHostPort(httpsAddr)
	if port == "443" {
		port = ""
	}
	return address(hostsOf(server)[0], port)
}

func address(host, port string) string {
	switch {
	case port != "":
		host = net.JoinHostPort(host, port)
	case strings.Contains(host, ":"):
		host = "[" + host + "]"
	}
	return "https://" + host
}
