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

// TestCloudflareUpdateFlow 验证 Cloudflare 适配器分页匹配 zone、创建与更新记录。
func TestCloudflareUpdateFlow(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	created := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cf-token" {
			t.Errorf("Authorization 错误: %q", r.Header.Get("Authorization"))
		}
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && path == "/client/v4/zones":
			page := r.URL.Query().Get("page")
			if page == "1" {
				_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"other-zone","name":"other.org"}],"result_info":{"page":1,"total_pages":2}}`))
			} else {
				_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"zone-1","name":"example.com"}],"result_info":{"page":2,"total_pages":2}}`))
			}
		case r.Method == http.MethodGet && path == "/client/v4/zones/zone-1/dns_records":
			if r.URL.Query().Get("type") != "A" || r.URL.Query().Get("name") != "home.example.com" {
				t.Errorf("查询记录参数错误: %v", r.URL.Query())
			}
			mu.Lock()
			isCreated := created
			mu.Unlock()
			if isCreated {
				_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"rec-1","name":"home.example.com","type":"A","content":"203.0.113.10"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"success":true,"result":[]}`))
			}
		case r.Method == http.MethodPost && path == "/client/v4/zones/zone-1/dns_records":
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if payload["type"] != "A" || payload["name"] != "home.example.com" ||
				payload["content"] != "203.0.113.10" || payload["ttl"] != float64(1) ||
				payload["proxied"] != false {
				t.Errorf("创建记录请求体错误: %v", payload)
			}
			mu.Lock()
			created = true
			methods = append(methods, "POST")
			mu.Unlock()
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"rec-1"}}`))
		case r.Method == http.MethodPatch && path == "/client/v4/zones/zone-1/dns_records/rec-1":
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if payload["content"] != "203.0.113.20" || payload["ttl"] != float64(120) {
				t.Errorf("更新记录请求体错误: %v", payload)
			}
			mu.Lock()
			methods = append(methods, "PATCH")
			mu.Unlock()
			_, _ = w.Write([]byte(`{"success":true,"result":{"id":"rec-1"}}`))
		default:
			t.Errorf("未预期请求: %s %s", r.Method, path)
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := &cloudflareProvider{baseURL: srv.URL + "/client/v4", client: srv.Client()}
	cfg := ProviderConfig{ID: "p1", Provider: "cloudflare", AccessKeySecret: "cf-token"}
	ctx := context.Background()
	if err := p.Update(ctx, cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.10", TTL: 0}); err != nil {
		t.Fatalf("首次 Update 创建失败: %v", err)
	}
	if err := p.Update(ctx, cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.20", TTL: 120}); err != nil {
		t.Fatalf("二次 Update 更新失败: %v", err)
	}
	mu.Lock()
	got := append([]string(nil), methods...)
	mu.Unlock()
	if strings.Join(got, ",") != "POST,PATCH" {
		t.Fatalf("写操作顺序 = %v, want POST,PATCH", got)
	}
}

// TestCloudflareError 验证 success=false 的响应转换为错误且不泄露 Token。
func TestCloudflareError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":1000,"message":"bad token"}]}`))
	}))
	defer srv.Close()
	p := &cloudflareProvider{baseURL: srv.URL + "/client/v4", client: srv.Client()}
	cfg := ProviderConfig{ID: "p1", Provider: "cloudflare", AccessKeySecret: "very-secret-token"}
	err := p.Update(context.Background(), cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.1"})
	if err == nil || !strings.Contains(err.Error(), "bad token") {
		t.Fatalf("应返回服务商错误消息，got %v", err)
	}
	if strings.Contains(err.Error(), "very-secret-token") {
		t.Fatal("错误信息不应包含 Token")
	}
}
