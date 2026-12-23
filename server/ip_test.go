package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestExtractIPv4 验证从常见响应文本中提取 IPv4。
func TestExtractIPv4(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"203.0.113.10", "203.0.113.10", true},
		{"Your IP is 203.0.113.10\n", "203.0.113.10", true},
		{"<html><body>198.51.100.7</body></html>", "198.51.100.7", true},
		{"999.1.2.3", "", false},
		{"no address here", "", false},
	}
	for _, tc := range cases {
		got, ok := extractIP(tc.in, FamilyIPv4)
		if ok != tc.ok || got != tc.want {
			t.Errorf("extractIP(%q) = (%q,%v), want (%q,%v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// TestExtractIPv6 验证从常见响应文本中提取 IPv6 且不返回 IPv4-mapped 地址。
func TestExtractIPv6(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"2409:8a00:1234::1", "2409:8a00:1234::1", true},
		{"Your IPv6: [2409:8a00:1234::2]\n", "2409:8a00:1234::2", true},
		{"203.0.113.10", "", false},
		{"::ffff:192.0.2.1", "", false},
		{"nothing", "", false},
	}
	for _, tc := range cases {
		got, ok := extractIP(tc.in, FamilyIPv6)
		if ok != tc.ok || got != tc.want {
			t.Errorf("extractIP(%q) = (%q,%v), want (%q,%v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// TestSelectAddressIPv6RegexFallback 验证 IPv6 正则命中与未命中回退并记录告警。
func TestSelectAddressIPv6RegexFallback(t *testing.T) {
	cands := []net.IP{net.ParseIP("2001:db8::1"), net.ParseIP("2409:8a00::2")}
	if got := selectAddress(FamilyIPv6, cands, `^2409:`, func(string, string, ...any) {}); got != "2409:8a00::2" {
		t.Fatalf("正则命中地址 = %q", got)
	}
	var logged string
	got := selectAddress(FamilyIPv6, cands, `^fd00:`, func(level, format string, args ...any) {
		logged = format
	})
	if got != "2001:db8::1" {
		t.Fatalf("未命中应回退首个地址，got %q", got)
	}
	if logged == "" {
		t.Fatal("未命中正则应记录告警日志")
	}
	if got := selectAddress(FamilyIPv4, []net.IP{net.ParseIP("203.0.113.1")}, `^2409:`, func(string, string, ...any) {}); got != "203.0.113.1" {
		t.Fatalf("IPv4 不应受 IPv6 正则影响，got %q", got)
	}
}

// TestURLFallback 验证首个 URL 失败后自动回退到第二个，并隐藏 query 中的令牌。
func TestURLFallback(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("Your IPv4 is 203.0.113.10\n"))
	}))
	defer good.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer bad.Close()

	var logMessages []string
	conf := IPConfig{
		Enable:  true,
		GetType: "url",
		URLs:    []string{bad.URL + "/ip?token=secret-token", good.URL + "/ip"},
	}
	got, err := DetectIP(context.Background(), FamilyIPv4, conf, nil, func(level, format string, args ...any) {
		logMessages = append(logMessages, format)
	})
	if err != nil {
		t.Fatalf("DetectIP() error = %v", err)
	}
	if got != "203.0.113.10" {
		t.Fatalf("got %q, want 203.0.113.10", got)
	}
	if len(logMessages) == 0 {
		t.Fatal("失败 URL 应记录告警日志")
	}
	if strings.Contains(strings.Join(logMessages, ""), "secret-token") {
		t.Fatal("日志不应包含 URL query 中的令牌")
	}
}

// TestURLErrors 验证超时、非 2xx、超大响应和未解析到 IP 的错误行为。
func TestURLErrors(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		_, _ = w.Write([]byte("203.0.113.1"))
	}))
	defer slow.Close()
	huge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", ipRequestBodyLimit+100)))
	}))
	defer huge.Close()
	noIP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("no address"))
	}))
	defer noIP.Close()
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "fail", http.StatusBadGateway)
	}))
	defer fail.Close()

	ctx := context.Background()
	client := &http.Client{Timeout: 50 * time.Millisecond}
	if _, err := DetectIP(ctx, FamilyIPv4, IPConfig{GetType: "url", URLs: []string{slow.URL}}, client, nil); err == nil {
		t.Error("超时应返回错误")
	}
	for name, url := range map[string]string{"huge": huge.URL, "noIP": noIP.URL, "fail": fail.URL} {
		if _, err := DetectIP(ctx, FamilyIPv4, IPConfig{GetType: "url", URLs: []string{url}}, nil, nil); err == nil {
			t.Errorf("%s 应返回错误", name)
		}
	}
	if _, err := DetectIP(ctx, FamilyIPv4, IPConfig{GetType: "url"}, nil, nil); err == nil {
		t.Error("URL 列表为空应返回错误")
	}
	if _, err := DetectIP(ctx, FamilyIPv4, IPConfig{GetType: "unknown"}, nil, nil); err == nil {
		t.Error("未知获取方式应返回错误")
	}
}

// TestDetectFromInterfaceLive 在当前主机存在非回环 IPv4 网卡时验证网卡模式成功路径。
func TestDetectFromInterfaceLive(t *testing.T) {
	ifaces, err := ListInterfaces()
	if err != nil {
		t.Fatalf("ListInterfaces() error = %v", err)
	}
	for _, iface := range ifaces {
		for _, addr := range iface.Addresses {
			ip := net.ParseIP(addr)
			if ip == nil || ip.To4() == nil {
				continue
			}
			got, err := DetectIP(context.Background(), FamilyIPv4, IPConfig{
				GetType:      "netInterface",
				NetInterface: iface.Name,
			}, nil, nil)
			if err != nil {
				t.Fatalf("DetectIP(%s) error = %v", iface.Name, err)
			}
			parsed := net.ParseIP(got)
			if parsed == nil || parsed.To4() == nil || parsed.IsLoopback() {
				t.Fatalf("DetectIP(%s) = %q, 应为非回环 IPv4", iface.Name, got)
			}
			return
		}
	}
	t.Skip("当前主机没有可作为测试样本的非回环 IPv4 网卡")
}

// TestDetectFromInterfaceErrors 验证不存在网卡返回错误，ListInterfaces 过滤回环地址。
func TestDetectFromInterfaceErrors(t *testing.T) {
	_, err := DetectIP(context.Background(), FamilyIPv4, IPConfig{
		GetType:      "netInterface",
		NetInterface: "definitely-not-exist-xyz",
	}, nil, nil)
	if err == nil {
		t.Fatal("不存在的网卡应返回错误")
	}
	ifaces, err := ListInterfaces()
	if err != nil {
		t.Fatalf("ListInterfaces() error = %v", err)
	}
	for _, iface := range ifaces {
		for _, addr := range iface.Addresses {
			if addr == "127.0.0.1" || addr == "::1" {
				t.Errorf("ListInterfaces 不应包含回环地址: %+v", iface)
			}
		}
	}
}
