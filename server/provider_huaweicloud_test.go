package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// TestSignHuaweiRequest 验证华为云签名头格式、参与签名头与签名长度。
func TestSignHuaweiRequest(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, "https://dns.example.com/v2.1/zones/zone1/recordsets", strings.NewReader(`{"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	signHuaweiRequest(req, "test-ak", "test-sk", []byte(`{"a":1}`))
	auth := req.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "SDK-HMAC-SHA256 Access=test-ak, SignedHeaders=content-type;host;x-sdk-date, Signature=") {
		t.Fatalf("Authorization 格式错误: %q", auth)
	}
	if req.Header.Get("X-Sdk-Date") == "" {
		t.Fatal("缺少 X-Sdk-Date")
	}
	sig := auth[strings.LastIndex(auth, "Signature=")+len("Signature="):]
	if len(sig) != 64 {
		t.Fatalf("签名长度 = %d, want 64", len(sig))
	}
	// GET 请求没有 Content-Type 时不应把 content-type 列入签名头。
	getReq, _ := http.NewRequest(http.MethodGet, "https://dns.example.com/v2/zones", nil)
	signHuaweiRequest(getReq, "test-ak", "test-sk", nil)
	if !strings.Contains(getReq.Header.Get("Authorization"), "SignedHeaders=host;x-sdk-date") {
		t.Fatalf("GET SignedHeaders 错误: %q", getReq.Header.Get("Authorization"))
	}
}

// TestHuaweicloudUpdateFlow 验证华为云适配器查询 zone/记录集后创建与更新。
func TestHuaweicloudUpdateFlow(t *testing.T) {
	var mu sync.Mutex
	var writes []string
	created := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "SDK-HMAC-SHA256 Access=test-ak, SignedHeaders=") || r.Header.Get("X-Sdk-Date") == "" {
			t.Errorf("签名头错误: auth=%q date=%q", auth, r.Header.Get("X-Sdk-Date"))
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v2/zones":
			_, _ = w.Write([]byte(`{"zones":[{"id":"zone-1","name":"example.com."}],"metadata":{"total_count":1}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v2.1/recordsets":
			if r.URL.Query().Get("name") != "home.example.com" || r.URL.Query().Get("type") != "A" {
				t.Errorf("查询记录集参数错误: %v", r.URL.Query())
			}
			mu.Lock()
			isCreated := created
			mu.Unlock()
			if isCreated {
				_, _ = w.Write([]byte(`{"recordsets":[{"id":"rec-1","name":"home.example.com.","type":"A","records":["203.0.113.10"],"zone_id":"zone-1"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"recordsets":[]}`))
			}
		case r.Method == http.MethodPost && r.URL.Path == "/v2.1/zones/zone-1/recordsets":
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if payload["name"] != "home.example.com." || payload["type"] != "A" ||
				payload["ttl"] != float64(300) || !recordsContain(payload["records"], "203.0.113.10") {
				t.Errorf("创建记录集请求体错误: %v", payload)
			}
			mu.Lock()
			created = true
			writes = append(writes, "POST")
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"rec-1"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/v2.1/zones/zone-1/recordsets/rec-1":
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if !recordsContain(payload["records"], "203.0.113.20") || payload["ttl"] != float64(600) {
				t.Errorf("更新记录集请求体错误: %v", payload)
			}
			mu.Lock()
			writes = append(writes, "PUT")
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"rec-1"}`))
		default:
			t.Errorf("未预期请求: %s %s", r.Method, r.URL.Path)
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := &huaweicloudProvider{endpoint: srv.URL, client: srv.Client()}
	cfg := ProviderConfig{ID: "p1", Provider: "huaweicloud", AccessKeyID: "test-ak", AccessKeySecret: "test-sk"}
	ctx := context.Background()
	if err := p.Update(ctx, cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.10", TTL: 0}); err != nil {
		t.Fatalf("首次 Update 创建失败: %v", err)
	}
	if err := p.Update(ctx, cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.20", TTL: 600}); err != nil {
		t.Fatalf("二次 Update 更新失败: %v", err)
	}
	mu.Lock()
	got := append([]string(nil), writes...)
	mu.Unlock()
	if strings.Join(got, ",") != "POST,PUT" {
		t.Fatalf("写操作顺序 = %v, want POST,PUT", got)
	}
}

// recordsContain 判断 JSON 解码后的 records 数组是否包含指定 IP。
func recordsContain(v any, want string) bool {
	arr, ok := v.([]any)
	if !ok || len(arr) != 1 {
		return false
	}
	got, _ := arr[0].(string)
	return got == want
}

// TestHuaweicloudError 验证华为云 HTTP 错误信息被返回且不泄露 SK。
func TestHuaweicloudError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"DNS.0001","message":"bad request"}}`))
	}))
	defer srv.Close()
	p := &huaweicloudProvider{endpoint: srv.URL, client: srv.Client()}
	cfg := ProviderConfig{ID: "p1", Provider: "huaweicloud", AccessKeyID: "ak", AccessKeySecret: "very-secret-sk"}
	err := p.Update(context.Background(), cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.1"})
	if err == nil || !strings.Contains(err.Error(), "DNS.0001") {
		t.Fatalf("应返回服务商错误，got %v", err)
	}
	if strings.Contains(err.Error(), "very-secret-sk") {
		t.Fatal("错误信息不应包含 SK")
	}
}
