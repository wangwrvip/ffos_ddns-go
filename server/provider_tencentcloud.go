package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// tencentCloudEndpoint 是腾讯云 DNSPod API 3.0 端点。
	tencentCloudEndpoint = "https://dnspod.tencentcloudapi.com"
	// tencentCloudVersion 是 DNSPod API 版本。
	tencentCloudVersion = "2021-03-23"
	// tencentCloudService 是 TC3 签名使用的服务名。
	tencentCloudService = "dnspod"
	// tencentDefaultLine 是默认解析线路。
	tencentDefaultLine = "默认"
)

// tencentCloudProvider 实现腾讯云 DNSPod 的记录创建与更新。
type tencentCloudProvider struct {
	endpoint string
	client   *http.Client
}

// newTencentCloudProvider 创建使用默认端点的腾讯云适配器。
func newTencentCloudProvider() *tencentCloudProvider {
	return &tencentCloudProvider{endpoint: tencentCloudEndpoint, client: defaultProviderHTTPClient}
}

// signTencentCloud 计算 TC3-HMAC-SHA256 Authorization 头，返回完整 Authorization 值与时间戳字符串。
func signTencentCloud(secretID, secretKey, host, action, payload string, timestamp int64) string {
	timestampStr := strconv.FormatInt(timestamp, 10)
	date := time.Unix(timestamp, 0).UTC().Format("2006-01-02")
	contentType := "application/json"
	lowerAction := strings.ToLower(action)
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + host + "\nx-tc-action:" + lowerAction + "\n"
	signedHeaders := "content-type;host;x-tc-action"
	hashedPayload := sha256Hex([]byte(payload))
	canonicalRequest := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + hashedPayload
	credentialScope := date + "/" + tencentCloudService + "/tc3_request"
	hashedCanonicalRequest := sha256Hex([]byte(canonicalRequest))
	stringToSign := "TC3-HMAC-SHA256\n" + timestampStr + "\n" + credentialScope + "\n" + hashedCanonicalRequest

	secretDate := hmacSHA256([]byte("TC3"+secretKey), date)
	secretService := hmacSHA256(secretDate, tencentCloudService)
	secretSigning := hmacSHA256(secretService, "tc3_request")
	signature := hex.EncodeToString(hmacSHA256(secretSigning, stringToSign))

	return "TC3-HMAC-SHA256 Credential=" + secretID + "/" + credentialScope +
		", SignedHeaders=" + signedHeaders + ", Signature=" + signature
}

// tencentResponseError 是腾讯云响应中的错误结构。
type tencentResponseError struct {
	Response struct {
		Error *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error"`
	} `json:"Response"`
}

// call 调用腾讯云 API：POST JSON + TC3 签名，并处理错误结构。
func (p *tencentCloudProvider) call(ctx context.Context, cfg ProviderConfig, action string, payload map[string]any, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("序列化腾讯云请求失败: %w", err)
	}
	u, err := url.Parse(p.endpoint)
	if err != nil {
		return fmt.Errorf("解析腾讯云端点失败: %w", err)
	}
	host := u.Host
	ts := time.Now().Unix()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("构造腾讯云请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-TC-Action", action)
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("X-TC-Version", tencentCloudVersion)
	req.Header.Set("Authorization", signTencentCloud(cfg.AccessKeyID, cfg.AccessKeySecret, host, action, string(body), ts))

	resp, err := providerHTTPClient(p.client).Do(req)
	if err != nil {
		return fmt.Errorf("调用腾讯云接口 %s 失败: %w", action, err)
	}
	defer resp.Body.Close()
	respBody, err := readBodyLimited(resp.Body, 1<<20)
	if err != nil {
		return fmt.Errorf("读取腾讯云响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("腾讯云接口 %s 返回 HTTP %d: %s", action, resp.StatusCode, sanitizeProviderMessage(string(respBody)))
	}
	var errEnvelope tencentResponseError
	if json.Unmarshal(respBody, &errEnvelope) == nil && errEnvelope.Response.Error != nil && errEnvelope.Response.Error.Code != "" {
		return fmt.Errorf("腾讯云接口 %s 返回错误 %s: %s", action,
			errEnvelope.Response.Error.Code, sanitizeProviderMessage(errEnvelope.Response.Error.Message))
	}
	if out != nil {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("解析腾讯云 %s 响应失败: %w", action, err)
		}
	}
	return nil
}

// listZones 分页列出账号下的根域名。
func (p *tencentCloudProvider) listZones(ctx context.Context, cfg ProviderConfig) ([]string, error) {
	var zones []string
	for offset := 0; offset < 60_000; offset += 3000 {
		var resp struct {
			Response struct {
				DomainList []struct {
					Domain string `json:"Domain"`
				} `json:"DomainList"`
			} `json:"Response"`
		}
		payload := map[string]any{"Offset": offset, "Limit": 3000}
		if err := p.call(ctx, cfg, "DescribeDomainList", payload, &resp); err != nil {
			return nil, err
		}
		for _, d := range resp.Response.DomainList {
			if strings.TrimSpace(d.Domain) != "" {
				zones = append(zones, d.Domain)
			}
		}
		if len(resp.Response.DomainList) < 3000 {
			break
		}
	}
	return zones, nil
}

// findRecord 查询指定域名与类型的记录，返回记录 ID（0 表示不存在）。
func (p *tencentCloudProvider) findRecord(ctx context.Context, cfg ProviderConfig, zone, rr, recordType string) (int64, error) {
	var resp struct {
		Response struct {
			RecordCountInfo struct {
				TotalCount int `json:"TotalCount"`
			} `json:"RecordCountInfo"`
			RecordList []struct {
				RecordID int64  `json:"RecordId"`
				Type     string `json:"Type"`
			} `json:"RecordList"`
		} `json:"Response"`
	}
	payload := map[string]any{
		"Domain":     zone,
		"Subdomain":  rr,
		"RecordType": recordType,
		"RecordLine": tencentDefaultLine,
		"Offset":     0,
		"Limit":      3000,
	}
	if err := p.call(ctx, cfg, "DescribeRecordList", payload, &resp); err != nil {
		return 0, err
	}
	for _, rec := range resp.Response.RecordList {
		if rec.RecordID != 0 && (rec.Type == "" || strings.EqualFold(rec.Type, recordType)) {
			return rec.RecordID, nil
		}
	}
	return 0, nil
}

// Update 实现 DNSProvider：查询记录后更新或创建腾讯云 DNSPod 解析记录。
func (p *tencentCloudProvider) Update(ctx context.Context, cfg ProviderConfig, record Record) error {
	zones, err := p.listZones(ctx, cfg)
	if err != nil {
		return err
	}
	fqdn := normalizeDomain(record.Domain)
	zone, rr, err := resolveZone(fqdn, zones)
	if err != nil {
		return err
	}
	recordID, err := p.findRecord(ctx, cfg, zone, rr, record.Type)
	if err != nil {
		return err
	}
	ttl := record.TTL
	if ttl <= 0 {
		ttl = 600
	}
	if recordID != 0 {
		payload := map[string]any{
			"Domain":     zone,
			"SubDomain":  rr,
			"RecordType": record.Type,
			"RecordLine": tencentDefaultLine,
			"RecordId":   recordID,
			"Value":      record.IP,
			"TTL":        ttl,
		}
		return p.call(ctx, cfg, "ModifyRecord", payload, nil)
	}
	payload := map[string]any{
		"Domain":     zone,
		"SubDomain":  rr,
		"RecordType": record.Type,
		"RecordLine": tencentDefaultLine,
		"Value":      record.IP,
		"TTL":        ttl,
	}
	return p.call(ctx, cfg, "CreateRecord", payload, nil)
}
