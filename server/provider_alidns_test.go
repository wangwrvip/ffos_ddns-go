package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// TestSignAliyun 验证阿里云签名对参数顺序不敏感、随内容变化且为 HMAC-SHA1 长度。
func TestSignAliyun(t *testing.T) {
	vals := url.Values{
		"AccessKeyId":      {"test-id"},
		"Action":           {"DescribeDomains"},
		"Format":           {"JSON"},
		"SignatureMethod":  {"HMAC-SHA1"},
		"SignatureNonce":   {"fixed-nonce"},
		"SignatureVersion": {"1.0"},
		"Timestamp":        {"2026-01-01T00:00:00Z"},
		"Version":          {"2015-01-09"},
	}
	sig1 := signAliyun(vals, "test-secret", http.MethodGet)
	sig2 := signAliyun(vals, "test-secret", http.MethodGet)
	if sig1 != sig2 {
		t.Fatalf("相同参数签名应一致: %q != %q", sig1, sig2)
	}
	raw, err := base64.StdEncoding.DecodeString(sig1)
	if err != nil || len(raw) != 20 {
		t.Fatalf("签名应为 20 字节 HMAC-SHA1 Base64: %q err=%v", sig1, err)
	}
	if sig1 == signAliyun(vals, "other-secret", http.MethodGet) {
		t.Fatal("不同密钥应产生不同签名")
	}
	vals.Set("Action", "UpdateDomainRecord")
	if sig1 == signAliyun(vals, "test-secret", http.MethodGet) {
		t.Fatal("参数变化应产生不同签名")
	}
}

// TestAlidnsUpdateFlow 验证阿里云适配器查询 zone/记录后创建或更新记录。
func TestAlidnsUpdateFlow(t *testing.T) {
	var mu sync.Mutex
	var actions []string
	created := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		action := q.Get("Action")
		mu.Lock()
		actions = append(actions, action)
		isCreated := created
		mu.Unlock()
		if q.Get("AccessKeyId") != "test-id" || q.Get("SignatureMethod") != "HMAC-SHA1" || q.Get("Signature") == "" {
			t.Errorf("公共参数缺失: %v", q)
		}
		switch action {
		case "DescribeDomains":
			_, _ = w.Write([]byte(`{"TotalCount":1,"Domains":{"Domain":[{"DomainName":"example.com"}]}}`))
		case "DescribeSubDomainRecords":
			if isCreated {
				_, _ = w.Write([]byte(`{"TotalCount":1,"DomainRecords":{"Record":[{"RecordId":"rec-1","RR":"home","Type":"A","Value":"203.0.113.10","TTL":600,"DomainName":"example.com"}]}}`))
			} else {
				_, _ = w.Write([]byte(`{"TotalCount":0,"DomainRecords":{"Record":[]}}`))
			}
		case "AddDomainRecord":
			if q.Get("DomainName") != "example.com" || q.Get("RR") != "home" || q.Get("Type") != "A" ||
				q.Get("Value") != "203.0.113.10" || q.Get("TTL") != "600" {
				t.Errorf("AddDomainRecord 参数错误: %v", q)
			}
			mu.Lock()
			created = true
			mu.Unlock()
			_, _ = w.Write([]byte(`{"RecordId":"rec-1"}`))
		case "UpdateDomainRecord":
			if q.Get("RecordId") != "rec-1" || q.Get("RR") != "home" || q.Get("Type") != "A" ||
				q.Get("Value") != "203.0.113.20" || q.Get("TTL") != "600" {
				t.Errorf("UpdateDomainRecord 参数错误: %v", q)
			}
			_, _ = w.Write([]byte(`{"RecordId":"rec-1"}`))
		default:
			t.Errorf("未知 Action: %s", action)
			http.Error(w, "unknown", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	p := &alidnsProvider{endpoint: srv.URL, client: srv.Client()}
	cfg := ProviderConfig{ID: "p1", Provider: "alidns", AccessKeyID: "test-id", AccessKeySecret: "test-secret"}
	ctx := context.Background()
	if err := p.Update(ctx, cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.10", TTL: 600}); err != nil {
		t.Fatalf("首次 Update 创建失败: %v", err)
	}
	if err := p.Update(ctx, cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.20", TTL: 600}); err != nil {
		t.Fatalf("二次 Update 更新失败: %v", err)
	}
	mu.Lock()
	gotActions := append([]string(nil), actions...)
	mu.Unlock()
	want := []string{"DescribeDomains", "DescribeSubDomainRecords", "AddDomainRecord", "DescribeDomains", "DescribeSubDomainRecords", "UpdateDomainRecord"}
	if strings.Join(gotActions, ",") != strings.Join(want, ",") {
		t.Fatalf("Action 序列 = %v, want %v", gotActions, want)
	}
}

// TestAlidnsError 验证阿里云错误响应被透传为可读错误且不包含密钥。
func TestAlidnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"Code":    "InvalidAccessKeyId.NotFound",
			"Message": "access key not found",
		})
	}))
	defer srv.Close()
	p := &alidnsProvider{endpoint: srv.URL, client: srv.Client()}
	cfg := ProviderConfig{ID: "p1", Provider: "alidns", AccessKeyID: "id", AccessKeySecret: "very-secret"}
	err := p.Update(context.Background(), cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.1"})
	if err == nil || !strings.Contains(err.Error(), "InvalidAccessKeyId.NotFound") {
		t.Fatalf("应返回服务商错误码，got %v", err)
	}
	if strings.Contains(err.Error(), "very-secret") {
		t.Fatal("错误信息不应包含密钥")
	}
}
