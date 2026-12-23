package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Record 表示一次待写入的 DNS 记录更新请求。
type Record struct {
	// Type 是记录类型："A" 或 "AAAA"。
	Type string
	// Domain 是完整域名（如 home.example.com）。
	Domain string
	// IP 是规范化后的地址字符串。
	IP string
	// TTL 是记录 TTL（秒）；0 表示使用服务商默认值。
	TTL int
}

// DNSProvider 是各 DNS 服务商适配器的统一接口。
type DNSProvider interface {
	// Update 查询并创建或更新一条 A/AAAA 记录。
	Update(ctx context.Context, cfg ProviderConfig, record Record) error
}

// defaultProviderHTTPClient 是所有服务商请求使用的默认 HTTP 客户端，单次请求超时 10 秒。
var defaultProviderHTTPClient = &http.Client{Timeout: 10 * time.Second}

// providerHTTPClient 返回非空的 HTTP 客户端，便于测试注入自定义 client。
func providerHTTPClient(client *http.Client) *http.Client {
	if client != nil {
		return client
	}
	return defaultProviderHTTPClient
}

// NewProvider 根据服务商标识创建对应适配器。
func NewProvider(name string) (DNSProvider, error) {
	switch name {
	case "alidns":
		return newAlidnsProvider(), nil
	case "tencentcloud":
		return newTencentCloudProvider(), nil
	case "cloudflare":
		return newCloudflareProvider(), nil
	case "huaweicloud":
		return newHuaweicloudProvider(), nil
	default:
		return nil, fmt.Errorf("不支持的服务商: %q", name)
	}
}

// normalizeDomain 统一域名格式：去空白、转小写、去掉末尾点。
func normalizeDomain(domain string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
}

// resolveZone 从服务商的 zone 列表中找 fqdn 的最长后缀匹配，返回根域名与主机记录（rr）。
// fqdn 等于根域名时 rr 返回 "@"。
func resolveZone(fqdn string, zones []string) (zone, rr string, err error) {
	fqdn = normalizeDomain(fqdn)
	for _, raw := range zones {
		z := normalizeDomain(raw)
		if z == "" {
			continue
		}
		if fqdn == z || strings.HasSuffix(fqdn, "."+z) {
			if len(z) > len(zone) {
				zone = z
			}
		}
	}
	if zone == "" {
		return "", "", fmt.Errorf("未找到根域名: %s", fqdn)
	}
	if fqdn == zone {
		return zone, "@", nil
	}
	return zone, strings.TrimSuffix(fqdn, "."+zone), nil
}

// readBodyLimited 读取响应体并限制最大字节数；调用方负责关闭响应体。
func readBodyLimited(r io.Reader, limit int64) ([]byte, error) {
	buf, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(buf)) > limit {
		return nil, errors.New("响应体过大")
	}
	return buf, nil
}

// sanitizeProviderMessage 清理并截断服务商返回的错误文本，避免日志过长或包含换行。
func sanitizeProviderMessage(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 512 {
		s = s[:512] + "..."
	}
	return s
}

// percentEncode 按 RFC3986 对字符串做百分号编码，保留未保留字符 A-Za-z0-9-_.~。
func percentEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

// canonicalQuery 把 url.Values 编码为按 key、value 排序并做 RFC3986 编码的查询串。
func canonicalQuery(vals url.Values) string {
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sortStrings(keys)
	parts := make([]string, 0, len(vals))
	for _, k := range keys {
		values := append([]string(nil), vals[k]...)
		sortStrings(values)
		for _, v := range values {
			parts = append(parts, percentEncode(k)+"="+percentEncode(v))
		}
	}
	return strings.Join(parts, "&")
}

// sortStrings 是 sort.Strings 的轻量封装，避免各文件重复导入 sort。
func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// sha256Hex 返回字符串的 SHA-256 十六进制摘要。
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// hmacSHA256 返回以 key 为密钥对 message 计算的 HMAC-SHA256 原始字节。
func hmacSHA256(key []byte, message string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(message))
	return mac.Sum(nil)
}

// cloneConfig 深拷贝配置切片，避免调用方与调度器共享可变切片。
func cloneConfig(cfg Config) Config {
	out := Config{IntervalSeconds: cfg.IntervalSeconds}
	out.Providers = make([]ProviderConfig, len(cfg.Providers))
	for i, p := range cfg.Providers {
		out.Providers[i] = cloneProviderConfig(p)
	}
	return out
}

// cloneProviderConfig 深拷贝单条服务商配置。
func cloneProviderConfig(p ProviderConfig) ProviderConfig {
	out := p
	out.IPv4.URLs = append([]string(nil), p.IPv4.URLs...)
	out.IPv4.Domains = append([]string(nil), p.IPv4.Domains...)
	out.IPv6.URLs = append([]string(nil), p.IPv6.URLs...)
	out.IPv6.Domains = append([]string(nil), p.IPv6.Domains...)
	return out
}
