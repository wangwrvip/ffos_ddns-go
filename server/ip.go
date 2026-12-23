package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// IPFamily 表示 IPv4 或 IPv6 协议族。
type IPFamily int

const (
	// FamilyIPv4 表示 IPv4。
	FamilyIPv4 IPFamily = 4
	// FamilyIPv6 表示 IPv6。
	FamilyIPv6 IPFamily = 6

	// ipRequestBodyLimit 限制公网 IP 接口响应体大小，防止异常大响应占用内存。
	ipRequestBodyLimit = 64 << 10
	// ipRequestTimeout 是单次 URL 获取 IP 的超时时间。
	ipRequestTimeout = 5 * time.Second
)

// InterfaceInfo 是提供给页面选择网卡的网卡信息。
type InterfaceInfo struct {
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
}

// ipv4ExtractRE 匹配文本中的 IPv4 候选串，要求前后不能紧邻字母数字，避免从 999.1.2.3 中截出 99.1.2.3。
var ipv4ExtractRE = regexp.MustCompile(`\b((25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])\.){3}(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])\b`)

// ipv6ExtractRE 匹配文本中的 IPv6 候选串（要求包含冒号）。
var ipv6ExtractRE = regexp.MustCompile(`[0-9A-Fa-f:.]+`)

// String 返回协议族的中文名称。
func (f IPFamily) String() string {
	if f == FamilyIPv6 {
		return "IPv6"
	}
	return "IPv4"
}

// recordType 返回协议族对应的 DNS 记录类型。
func (f IPFamily) recordType() string {
	if f == FamilyIPv6 {
		return "AAAA"
	}
	return "A"
}

// DetectIP 按配置获取指定协议族的当前地址；GetType 支持 netInterface 与 url。
// logf 可为空，用于记录 IPv6 正则未命中时的回退告警。
func DetectIP(ctx context.Context, family IPFamily, conf IPConfig, client *http.Client, logf func(level, format string, args ...any)) (string, error) {
	if logf == nil {
		logf = func(string, string, ...any) {}
	}
	switch conf.GetType {
	case "netInterface":
		return detectFromInterface(family, conf, logf)
	case "url":
		return detectFromURLs(ctx, family, conf, client, logf)
	default:
		return "", fmt.Errorf("%s 获取方式不合法: %q", family, conf.GetType)
	}
}

// detectFromInterface 从本机网卡读取地址；empty NetInterface 表示全部已启用非回环网卡。
func detectFromInterface(family IPFamily, conf IPConfig, logf func(string, string, ...any)) (string, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", fmt.Errorf("读取网卡列表失败: %w", err)
	}
	sort.Slice(ifaces, func(i, j int) bool { return ifaces[i].Name < ifaces[j].Name })

	target := strings.TrimSpace(conf.NetInterface)
	var candidates []net.IP
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if target != "" && iface.Name != target {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch a := addr.(type) {
			case *net.IPNet:
				ip = a.IP
			case *net.IPAddr:
				ip = a.IP
			}
			if ip == nil || !isUsableAddr(ip, family) {
				continue
			}
			candidates = append(candidates, ip)
		}
	}
	if len(candidates) == 0 {
		ifaceDesc := target
		if ifaceDesc == "" {
			ifaceDesc = "全部网卡"
		}
		return "", fmt.Errorf("未找到可用的 %s 地址（网卡=%s）", family, ifaceDesc)
	}
	return selectAddress(family, candidates, conf.IPv6Reg, logf), nil
}

// isUsableAddr 判断地址是否属于指定协议族且非回环、未指定、多播或链路本地。
func isUsableAddr(ip net.IP, family IPFamily) bool {
	if family == FamilyIPv4 {
		if ip.To4() == nil {
			return false
		}
	} else if ip.To4() != nil {
		return false
	}
	if ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() {
		return false
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return false
	}
	return true
}

// selectAddress 从候选地址中选择结果：IPv6 配置了正则时优先返回首个匹配地址，
// 未命中则记录告警并回退首个候选地址。
func selectAddress(family IPFamily, candidates []net.IP, ipv6Reg string, logf func(string, string, ...any)) string {
	first := candidates[0].String()
	if family != FamilyIPv6 || strings.TrimSpace(ipv6Reg) == "" {
		return first
	}
	re, err := regexp.Compile(strings.TrimSpace(ipv6Reg))
	if err != nil {
		return first
	}
	for _, ip := range candidates {
		if re.MatchString(ip.String()) {
			return ip.String()
		}
	}
	logf("warn", "IPv6 地址未匹配正则 %q，回退使用首个地址 %s", ipv6Reg, first)
	return first
}

// detectFromURLs 依次请求配置的 URL，返回首个成功提取的指定协议族地址。
func detectFromURLs(ctx context.Context, family IPFamily, conf IPConfig, client *http.Client, logf func(string, string, ...any)) (string, error) {
	if len(conf.URLs) == 0 {
		return "", fmt.Errorf("%s URL 获取地址列表为空", family)
	}
	if client == nil {
		client = &http.Client{Timeout: ipRequestTimeout}
	}
	attempts := 0
	errs := make([]string, 0, len(conf.URLs))
	for _, raw := range conf.URLs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		attempts++
		ip, err := fetchIPFromURL(ctx, family, raw, client)
		if err == nil {
			return ip, nil
		}
		safe := safeURLForLog(raw)
		logf("warn", "从 %s 获取 %s 失败: %v", safe, family, err)
		errs = append(errs, fmt.Sprintf("%s: %v", safe, err))
	}
	if attempts == 0 {
		return "", fmt.Errorf("%s URL 获取地址列表为空", family)
	}
	return "", fmt.Errorf("获取 %s 失败，%d 个 URL 均不可用: %s", family, attempts, strings.Join(errs, "; "))
}

// fetchIPFromURL 请求单个 URL 并提取 IP。
func fetchIPFromURL(ctx context.Context, family IPFamily, rawURL string, client *http.Client) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, ipRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("Accept", "text/plain")
	req.Header.Set("User-Agent", "ffos-ddns-go/"+version)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", fmt.Errorf("HTTP 状态码 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, ipRequestBodyLimit+1))
	if err != nil {
		return "", fmt.Errorf("读取响应失败: %w", err)
	}
	if len(body) > ipRequestBodyLimit {
		return "", errors.New("响应内容超过 64 KiB 限制")
	}
	ip, ok := extractIP(string(body), family)
	if !ok {
		return "", fmt.Errorf("响应中未找到合法的 %s 地址", family)
	}
	return ip, nil
}

// extractIP 从文本中提取并校验指定协议族的 IP 地址。
func extractIP(text string, family IPFamily) (string, bool) {
	if family == FamilyIPv4 {
		for _, candidate := range ipv4ExtractRE.FindAllString(text, -1) {
			ip := net.ParseIP(candidate)
			if ip != nil && ip.To4() != nil {
				return ip.To4().String(), true
			}
		}
		return "", false
	}
	for _, candidate := range ipv6ExtractRE.FindAllString(text, -1) {
		candidate = strings.TrimSpace(strings.Trim(candidate, "[]"))
		if !strings.Contains(candidate, ":") {
			continue
		}
		ip := net.ParseIP(candidate)
		if ip != nil && ip.To4() == nil {
			return ip.String(), true
		}
	}
	return "", false
}

// ListInterfaces 返回已启用非回环网卡及地址，按网卡名排序，供页面选择。
func ListInterfaces() ([]InterfaceInfo, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("读取网卡列表失败: %w", err)
	}
	sort.Slice(ifaces, func(i, j int) bool { return ifaces[i].Name < ifaces[j].Name })
	out := make([]InterfaceInfo, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		info := InterfaceInfo{Name: iface.Name, Addresses: []string{}}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch a := addr.(type) {
			case *net.IPNet:
				ip = a.IP
			case *net.IPAddr:
				ip = a.IP
			}
			if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
				continue
			}
			info.Addresses = append(info.Addresses, ip.String())
		}
		out = append(out, info)
	}
	return out, nil
}

// safeURLForLog 只保留 URL 的 scheme、host 与 path，避免日志泄露 query 中的令牌。
func safeURLForLog(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.User = nil
	return u.String()
}
