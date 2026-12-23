package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// alidnsEndpoint 是阿里云 DNS 的 RPC 接口地址。
const alidnsEndpoint = "https://alidns.aliyuncs.com/"

// alidnsProvider 实现阿里云 DNS（Alidns）的记录创建与更新。
type alidnsProvider struct {
	endpoint string
	client   *http.Client
}

// newAlidnsProvider 创建使用默认端点的阿里云适配器。
func newAlidnsProvider() *alidnsProvider {
	return &alidnsProvider{endpoint: alidnsEndpoint, client: defaultProviderHTTPClient}
}

// signAliyun 计算阿里云 RPC 签名：HMAC-SHA1(Base64)，密钥为 AccessKeySecret + "&"。
// 入参 vals 不应包含 Signature；返回签名值。
func signAliyun(vals url.Values, secret, httpMethod string) string {
	filtered := url.Values{}
	for k, v := range vals {
		if k == "Signature" {
			continue
		}
		filtered[k] = v
	}
	canonical := canonicalQuery(filtered)
	stringToSign := strings.ToUpper(httpMethod) + "&%2F&" + percentEncode(canonical)
	mac := hmac.New(sha1.New, []byte(secret+"&"))
	_, _ = mac.Write([]byte(stringToSign))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// randomNonce 生成 16 字节随机数的十六进制串，作为阿里云 SignatureNonce。
func randomNonce() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return hex.EncodeToString(buf[:])
}

// call 向阿里云 RPC 接口发起 GET 请求并解析 JSON 响应。
func (p *alidnsProvider) call(ctx context.Context, cfg ProviderConfig, action string, params map[string]string, out any) error {
	vals := url.Values{}
	for k, v := range params {
		if strings.TrimSpace(v) != "" {
			vals.Set(k, v)
		}
	}
	vals.Set("Action", action)
	vals.Set("Format", "JSON")
	vals.Set("Version", "2015-01-09")
	vals.Set("AccessKeyId", cfg.AccessKeyID)
	vals.Set("SignatureMethod", "HMAC-SHA1")
	vals.Set("SignatureVersion", "1.0")
	vals.Set("Timestamp", time.Now().UTC().Format("2006-01-02T15:04:05Z"))
	vals.Set("SignatureNonce", randomNonce())
	vals.Set("Signature", signAliyun(vals, cfg.AccessKeySecret, http.MethodGet))

	reqURL := strings.TrimRight(p.endpoint, "/") + "/?" + canonicalQuery(vals)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return fmt.Errorf("构造阿里云请求失败: %w", err)
	}
	resp, err := providerHTTPClient(p.client).Do(req)
	if err != nil {
		return fmt.Errorf("调用阿里云接口 %s 失败: %w", action, err)
	}
	defer resp.Body.Close()
	body, err := readBodyLimited(resp.Body, 1<<20)
	if err != nil {
		return fmt.Errorf("读取阿里云响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("阿里云接口 %s 返回 HTTP %d: %s", action, resp.StatusCode, sanitizeProviderMessage(string(body)))
	}
	// 阿里云错误响应也可能带 2xx 状态码，统一检查 Code 字段。
	var errResp struct {
		Code    string `json:"Code"`
		Message string `json:"Message"`
	}
	if json.Unmarshal(body, &errResp) == nil && errResp.Code != "" {
		return fmt.Errorf("阿里云接口 %s 返回错误 %s: %s", action, errResp.Code, sanitizeProviderMessage(errResp.Message))
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("解析阿里云 %s 响应失败: %w", action, err)
		}
	}
	return nil
}

// alidnsDomainsResp 是 DescribeDomains 的响应结构。
type alidnsDomainsResp struct {
	TotalCount int `json:"TotalCount"`
	Domains    struct {
		Domain []struct {
			DomainName string `json:"DomainName"`
		} `json:"Domain"`
	} `json:"Domains"`
}

// listZones 分页列出账号下的根域名。
func (p *alidnsProvider) listZones(ctx context.Context, cfg ProviderConfig) ([]string, error) {
	var zones []string
	for page := 1; page <= 50; page++ {
		var resp alidnsDomainsResp
		params := map[string]string{
			"PageNumber": strconv.Itoa(page),
			"PageSize":   "100",
		}
		if err := p.call(ctx, cfg, "DescribeDomains", params, &resp); err != nil {
			return nil, err
		}
		for _, d := range resp.Domains.Domain {
			if strings.TrimSpace(d.DomainName) != "" {
				zones = append(zones, d.DomainName)
			}
		}
		if len(resp.Domains.Domain) < 100 || (resp.TotalCount > 0 && len(zones) >= resp.TotalCount) {
			break
		}
	}
	return zones, nil
}

// alidnsRecordsResp 是 DescribeSubDomainRecords 的响应结构。
type alidnsRecordsResp struct {
	TotalCount    int `json:"TotalCount"`
	DomainRecords struct {
		Record []struct {
			RecordID   string `json:"RecordId"`
			RR         string `json:"RR"`
			Type       string `json:"Type"`
			Value      string `json:"Value"`
			TTL        int    `json:"TTL"`
			DomainName string `json:"DomainName"`
		} `json:"Record"`
	} `json:"DomainRecords"`
}

// findRecord 查询指定完整域名的 A/AAAA 记录，返回匹配的记录 ID（不存在返回空串）。
func (p *alidnsProvider) findRecord(ctx context.Context, cfg ProviderConfig, zone, rr, recordType, fqdn string) (string, error) {
	for page := 1; page <= 20; page++ {
		var resp alidnsRecordsResp
		params := map[string]string{
			"SubDomain":  fqdn,
			"Type":       recordType,
			"PageNumber": strconv.Itoa(page),
			"PageSize":   "100",
		}
		if err := p.call(ctx, cfg, "DescribeSubDomainRecords", params, &resp); err != nil {
			return "", err
		}
		for _, rec := range resp.DomainRecords.Record {
			if !strings.EqualFold(rec.Type, recordType) {
				continue
			}
			recDomain := normalizeDomain(rec.DomainName)
			if recDomain != "" && recDomain != zone {
				continue
			}
			recRR := rec.RR
			if recRR == "" {
				recRR = "@"
			}
			if recRR == rr {
				return rec.RecordID, nil
			}
		}
		if len(resp.DomainRecords.Record) < 100 || (resp.TotalCount > 0 && page*100 >= resp.TotalCount) {
			break
		}
	}
	return "", nil
}

// Update 实现 DNSProvider：查询记录后更新或创建阿里云解析记录。
func (p *alidnsProvider) Update(ctx context.Context, cfg ProviderConfig, record Record) error {
	zones, err := p.listZones(ctx, cfg)
	if err != nil {
		return err
	}
	fqdn := normalizeDomain(record.Domain)
	zone, rr, err := resolveZone(fqdn, zones)
	if err != nil {
		return err
	}
	recordID, err := p.findRecord(ctx, cfg, zone, rr, record.Type, fqdn)
	if err != nil {
		return err
	}
	if recordID != "" {
		params := map[string]string{
			"RecordId": recordID,
			"RR":       rr,
			"Type":     record.Type,
			"Value":    record.IP,
		}
		if record.TTL > 0 {
			params["TTL"] = strconv.Itoa(record.TTL)
		}
		return p.call(ctx, cfg, "UpdateDomainRecord", params, nil)
	}
	params := map[string]string{
		"DomainName": zone,
		"RR":         rr,
		"Type":       record.Type,
		"Value":      record.IP,
	}
	if record.TTL > 0 {
		params["TTL"] = strconv.Itoa(record.TTL)
	}
	return p.call(ctx, cfg, "AddDomainRecord", params, nil)
}
