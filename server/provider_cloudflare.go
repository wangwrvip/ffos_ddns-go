package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// cloudflareBaseURL 是 Cloudflare API v4 的基础地址。
const cloudflareBaseURL = "https://api.cloudflare.com/client/v4"

// cloudflareProvider 实现 Cloudflare DNS 的记录创建与更新。
type cloudflareProvider struct {
	baseURL string
	client  *http.Client
}

// newCloudflareProvider 创建使用默认端点的 Cloudflare 适配器。
func newCloudflareProvider() *cloudflareProvider {
	return &cloudflareProvider{baseURL: cloudflareBaseURL, client: defaultProviderHTTPClient}
}

// cloudflareError 是 Cloudflare 响应 errors 数组中的单项。
type cloudflareError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// cloudflareEnvelope 是 Cloudflare API 的统一响应信封。
type cloudflareEnvelope struct {
	Success    bool              `json:"success"`
	Errors     []cloudflareError `json:"errors"`
	Result     json.RawMessage   `json:"result"`
	ResultInfo struct {
		Page       int `json:"page"`
		TotalPages int `json:"total_pages"`
	} `json:"result_info"`
}

// request 发起 Cloudflare API 请求，校验 success 并返回响应信封。
func (p *cloudflareProvider) request(ctx context.Context, cfg ProviderConfig, method, path string, query url.Values, body any) (*cloudflareEnvelope, error) {
	reqURL := strings.TrimRight(p.baseURL, "/") + path
	if len(query) > 0 {
		reqURL += "?" + query.Encode()
	}
	var reader *bytes.Reader
	if body != nil {
		byt, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("序列化 Cloudflare 请求失败: %w", err)
		}
		reader = bytes.NewReader(byt)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reader)
	if err != nil {
		return nil, fmt.Errorf("构造 Cloudflare 请求失败: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+cfg.AccessKeySecret)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := providerHTTPClient(p.client).Do(req)
	if err != nil {
		return nil, fmt.Errorf("调用 Cloudflare API %s %s 失败: %w", method, path, err)
	}
	defer resp.Body.Close()
	respBody, err := readBodyLimited(resp.Body, 1<<20)
	if err != nil {
		return nil, fmt.Errorf("读取 Cloudflare 响应失败: %w", err)
	}
	var env cloudflareEnvelope
	parseErr := json.Unmarshal(respBody, &env)
	if parseErr != nil {
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return nil, fmt.Errorf("Cloudflare API %s %s 返回 HTTP %d: %s", method, path, resp.StatusCode, sanitizeProviderMessage(string(respBody)))
		}
		return nil, fmt.Errorf("解析 Cloudflare 响应失败: %w", parseErr)
	}
	if !env.Success || resp.StatusCode < 200 || resp.StatusCode > 299 {
		msgs := make([]string, 0, len(env.Errors))
		for _, e := range env.Errors {
			msgs = append(msgs, fmt.Sprintf("%d %s", e.Code, e.Message))
		}
		if len(msgs) == 0 {
			msgs = append(msgs, sanitizeProviderMessage(string(respBody)))
		}
		return nil, fmt.Errorf("Cloudflare API %s %s 失败(HTTP %d): %s", method, path, resp.StatusCode, sanitizeProviderMessage(strings.Join(msgs, "; ")))
	}
	return &env, nil
}

// findRecord 查询指定完整域名与类型的记录，返回记录 ID（不存在返回空串）。
func (p *cloudflareProvider) findRecord(ctx context.Context, cfg ProviderConfig, zoneID, fqdn, recordType string) (string, error) {
	query := url.Values{
		"type":     {recordType},
		"name":     {fqdn},
		"per_page": {"100"},
	}
	path := "/zones/" + url.PathEscape(zoneID) + "/dns_records"
	env, err := p.request(ctx, cfg, http.MethodGet, path, query, nil)
	if err != nil {
		return "", err
	}
	var records []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Type    string `json:"type"`
		Content string `json:"content"`
		TTL     int    `json:"ttl"`
	}
	if err := json.Unmarshal(env.Result, &records); err != nil {
		return "", fmt.Errorf("解析 Cloudflare dns_records 响应失败: %w", err)
	}
	for _, rec := range records {
		if strings.EqualFold(rec.Type, recordType) && normalizeDomain(rec.Name) == normalizeDomain(fqdn) {
			return rec.ID, nil
		}
	}
	return "", nil
}

// findZoneID 根据完整域名匹配最长后缀 zone，返回 zone ID 与根域名。
func (p *cloudflareProvider) findZoneID(ctx context.Context, cfg ProviderConfig, fqdn string) (string, string, error) {
	// 先获取名称列表并确定根域名，再按名称查询 zone ID，避免一次性拉取全部 zone 详情。
	for page := 1; page <= 100; page++ {
		query := url.Values{
			"per_page": {"50"},
			"page":     {strconv.Itoa(page)},
		}
		env, err := p.request(ctx, cfg, http.MethodGet, "/zones", query, nil)
		if err != nil {
			return "", "", err
		}
		var batch []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(env.Result, &batch); err != nil {
			return "", "", fmt.Errorf("解析 Cloudflare zones 响应失败: %w", err)
		}
		zoneNames := make([]string, 0, len(batch))
		ids := make(map[string]string, len(batch))
		for _, z := range batch {
			zoneNames = append(zoneNames, z.Name)
			ids[normalizeDomain(z.Name)] = z.ID
		}
		if zone, _, err := resolveZone(fqdn, zoneNames); err == nil {
			return ids[zone], zone, nil
		}
		if env.ResultInfo.TotalPages == 0 || page >= env.ResultInfo.TotalPages || len(batch) == 0 {
			break
		}
	}
	return "", "", fmt.Errorf("未找到根域名: %s", normalizeDomain(fqdn))
}

// Update 实现 DNSProvider：查询记录后更新或创建 Cloudflare 解析记录。
func (p *cloudflareProvider) Update(ctx context.Context, cfg ProviderConfig, record Record) error {
	fqdn := normalizeDomain(record.Domain)
	zoneID, _, err := p.findZoneID(ctx, cfg, fqdn)
	if err != nil {
		return err
	}
	ttl := record.TTL
	if ttl <= 0 {
		ttl = 1 // Cloudflare 1 表示 Auto
	}
	payload := map[string]any{
		"type":    record.Type,
		"name":    fqdn,
		"content": record.IP,
		"ttl":     ttl,
		"proxied": false,
	}
	recordID, err := p.findRecord(ctx, cfg, zoneID, fqdn, record.Type)
	if err != nil {
		return err
	}
	if recordID != "" {
		path := "/zones/" + url.PathEscape(zoneID) + "/dns_records/" + url.PathEscape(recordID)
		_, err := p.request(ctx, cfg, http.MethodPatch, path, nil, payload)
		return err
	}
	path := "/zones/" + url.PathEscape(zoneID) + "/dns_records"
	_, err = p.request(ctx, cfg, http.MethodPost, path, nil, payload)
	return err
}
