package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// huaweicloudEndpoint 是华为云 DNS API 端点。
const huaweicloudEndpoint = "https://dns.myhuaweicloud.com"

// huaweicloudProvider 实现华为云 DNS 的记录创建与更新。
type huaweicloudProvider struct {
	endpoint string
	client   *http.Client
}

// newHuaweicloudProvider 创建使用默认端点的华为云适配器。
func newHuaweicloudProvider() *huaweicloudProvider {
	return &huaweicloudProvider{endpoint: huaweicloudEndpoint, client: defaultProviderHTTPClient}
}

// signHuaweiRequest 按华为云 SDK-HMAC-SHA256 规范为请求写入 X-Sdk-Date 与 Authorization 头。
func signHuaweiRequest(req *http.Request, accessKey, secretKey string, body []byte) {
	xDate := time.Now().UTC().Format("20060102T150405Z")
	req.Header.Set("X-Sdk-Date", xDate)

	// 参与签名的头：host、content-type（若有）以及其他已设置的头，按名称排序。
	headerValues := map[string]string{"host": req.URL.Host}
	for k, vals := range req.Header {
		ck := strings.ToLower(k)
		if ck == "authorization" {
			continue
		}
		headerValues[ck] = strings.TrimSpace(strings.Join(vals, ","))
	}
	signedHeaders := make([]string, 0, len(headerValues))
	for k := range headerValues {
		signedHeaders = append(signedHeaders, k)
	}
	sort.Strings(signedHeaders)

	var canonicalHeaders strings.Builder
	for _, k := range signedHeaders {
		canonicalHeaders.WriteString(k)
		canonicalHeaders.WriteString(":")
		canonicalHeaders.WriteString(headerValues[k])
		canonicalHeaders.WriteString("\n")
	}

	// CanonicalURI：逐段编码并保证以 / 结尾（与上游实现一致）。
	segments := strings.Split(req.URL.Path, "/")
	escaped := make([]string, 0, len(segments))
	for _, seg := range segments {
		escaped = append(escaped, percentEncode(seg))
	}
	canonicalURI := strings.Join(escaped, "/")
	if canonicalURI == "" || !strings.HasSuffix(canonicalURI, "/") {
		canonicalURI += "/"
	}

	// CanonicalQueryString：按 key/value 排序编码。
	queryVals := req.URL.Query()
	canonicalQueryStr := canonicalQuery(queryVals)
	req.URL.RawQuery = canonicalQueryStr

	payloadHash := sha256Hex(body)
	canonicalRequest := req.Method + "\n" + canonicalURI + "\n" + canonicalQueryStr + "\n" +
		canonicalHeaders.String() + "\n" + strings.Join(signedHeaders, ";") + "\n" + payloadHash
	stringToSign := "SDK-HMAC-SHA256\n" + xDate + "\n" + sha256Hex([]byte(canonicalRequest))
	signature := fmt.Sprintf("%x", hmacSHA256([]byte(secretKey), stringToSign))
	auth := fmt.Sprintf("SDK-HMAC-SHA256 Access=%s, SignedHeaders=%s, Signature=%s",
		accessKey, strings.Join(signedHeaders, ";"), signature)
	req.Header.Set("Authorization", auth)
}

// request 向华为云 DNS 发起请求并解析响应。
func (p *huaweicloudProvider) request(ctx context.Context, cfg ProviderConfig, method, path string, query url.Values, payload any, out any) error {
	var body []byte
	if payload != nil {
		byt, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("序列化华为云请求失败: %w", err)
		}
		body = byt
	}
	reqURL := strings.TrimRight(p.endpoint, "/") + path
	if len(query) > 0 {
		reqURL += "?" + query.Encode()
	}
	var reader *bytes.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reader)
	if err != nil {
		return fmt.Errorf("构造华为云请求失败: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	signHuaweiRequest(req, cfg.AccessKeyID, cfg.AccessKeySecret, body)

	resp, err := providerHTTPClient(p.client).Do(req)
	if err != nil {
		return fmt.Errorf("调用华为云 API %s %s 失败: %w", method, path, err)
	}
	defer resp.Body.Close()
	respBody, err := readBodyLimited(resp.Body, 1<<20)
	if err != nil {
		return fmt.Errorf("读取华为云响应失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("华为云 API %s %s 返回 HTTP %d: %s", method, path, resp.StatusCode, sanitizeProviderMessage(string(respBody)))
	}
	if out != nil {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("解析华为云响应失败: %w", err)
		}
	}
	return nil
}

// huaweiZone 是华为云 zone 列表项。
type huaweiZone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// listZones 分页列出账号下的公网 zone。
func (p *huaweicloudProvider) listZones(ctx context.Context, cfg ProviderConfig) ([]huaweiZone, error) {
	var zones []huaweiZone
	for offset := 0; offset < 60_000; offset += 500 {
		query := url.Values{
			"limit":  {"500"},
			"offset": {fmt.Sprintf("%d", offset)},
		}
		var resp struct {
			Zones    []huaweiZone `json:"zones"`
			Metadata struct {
				TotalCount int `json:"total_count"`
			} `json:"metadata"`
		}
		if err := p.request(ctx, cfg, http.MethodGet, "/v2/zones", query, nil, &resp); err != nil {
			return nil, err
		}
		zones = append(zones, resp.Zones...)
		if len(resp.Zones) < 500 || (resp.Metadata.TotalCount > 0 && len(zones) >= resp.Metadata.TotalCount) {
			break
		}
	}
	return zones, nil
}

// findZone 解析完整域名对应的 zone ID、根域名与主机记录名。
func (p *huaweicloudProvider) findZone(ctx context.Context, cfg ProviderConfig, fqdn string) (string, string, string, error) {
	zones, err := p.listZones(ctx, cfg)
	if err != nil {
		return "", "", "", err
	}
	names := make([]string, 0, len(zones))
	ids := make(map[string]string, len(zones))
	for _, z := range zones {
		names = append(names, z.Name)
		ids[normalizeDomain(z.Name)] = z.ID
	}
	zone, rr, err := resolveZone(fqdn, names)
	if err != nil {
		return "", "", "", err
	}
	return ids[zone], zone, rr, nil
}

// findRecord 查询指定域名的记录集，返回记录集 ID（不存在返回空串）。
func (p *huaweicloudProvider) findRecord(ctx context.Context, cfg ProviderConfig, zoneID, fqdn, recordType string) (string, string, error) {
	query := url.Values{
		"name": {fqdn},
		"type": {recordType},
	}
	var resp struct {
		Recordsets []struct {
			ID      string   `json:"id"`
			Name    string   `json:"name"`
			Type    string   `json:"type"`
			TTL     int      `json:"ttl"`
			Records []string `json:"records"`
			ZoneID  string   `json:"zone_id"`
		} `json:"recordsets"`
	}
	if err := p.request(ctx, cfg, http.MethodGet, "/v2.1/recordsets", query, nil, &resp); err != nil {
		return "", "", err
	}
	for _, rec := range resp.Recordsets {
		if !strings.EqualFold(rec.Type, recordType) {
			continue
		}
		if normalizeDomain(rec.Name) != normalizeDomain(fqdn) {
			continue
		}
		if rec.ZoneID != "" && zoneID != "" && rec.ZoneID != zoneID {
			continue
		}
		name := rec.Name
		if name == "" {
			name = fqdn + "."
		}
		return rec.ID, name, nil
	}
	return "", "", nil
}

// Update 实现 DNSProvider：查询记录集后更新或创建华为云解析记录。
func (p *huaweicloudProvider) Update(ctx context.Context, cfg ProviderConfig, record Record) error {
	fqdn := normalizeDomain(record.Domain)
	zoneID, _, _, err := p.findZone(ctx, cfg, fqdn)
	if err != nil {
		return err
	}
	ttl := record.TTL
	if ttl <= 0 {
		ttl = 300
	}
	recordID, existingName, err := p.findRecord(ctx, cfg, zoneID, fqdn, record.Type)
	if err != nil {
		return err
	}
	name := fqdn + "."
	if existingName != "" {
		name = existingName
	}
	payload := map[string]any{
		"name":    name,
		"type":    record.Type,
		"ttl":     ttl,
		"records": []string{record.IP},
	}
	if recordID != "" {
		path := "/v2.1/zones/" + url.PathEscape(zoneID) + "/recordsets/" + url.PathEscape(recordID)
		return p.request(ctx, cfg, http.MethodPut, path, nil, payload, nil)
	}
	path := "/v2.1/zones/" + url.PathEscape(zoneID) + "/recordsets"
	return p.request(ctx, cfg, http.MethodPost, path, nil, payload, nil)
}
