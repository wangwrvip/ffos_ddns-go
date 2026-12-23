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

// TestSignTencentCloud 验证 TC3 签名输出格式与确定性。
func TestSignTencentCloud(t *testing.T) {
	ts := int64(1767225600)
	payload := `{"Domain":"example.com"}`
	sig1 := signTencentCloud("sid", "skey", "dnspod.tencentcloudapi.com", "CreateRecord", payload, ts)
	sig2 := signTencentCloud("sid", "skey", "dnspod.tencentcloudapi.com", "CreateRecord", payload, ts)
	if sig1 != sig2 {
		t.Fatalf("相同输入签名应一致: %q != %q", sig1, sig2)
	}
	if !strings.HasPrefix(sig1, "TC3-HMAC-SHA256 Credential=sid/") {
		t.Fatalf("Authorization 前缀错误: %q", sig1)
	}
	if !strings.Contains(sig1, "SignedHeaders=content-type;host;x-tc-action") {
		t.Fatalf("SignedHeaders 缺失: %q", sig1)
	}
	if sig1 == signTencentCloud("sid", "other", "dnspod.tencentcloudapi.com", "CreateRecord", payload, ts) {
		t.Fatal("不同密钥应产生不同签名")
	}
}

// TestTencentCloudUpdateFlow 验证腾讯云适配器查询后创建与更新记录。
func TestTencentCloudUpdateFlow(t *testing.T) {
	var mu sync.Mutex
	var actions []string
	created := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := r.Header.Get("X-TC-Action")
		if r.Method != http.MethodPost || r.Header.Get("X-TC-Version") != tencentCloudVersion {
			t.Errorf("请求头错误: method=%s version=%s", r.Method, r.Header.Get("X-TC-Version"))
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "TC3-HMAC-SHA256 Credential=sid/") {
			t.Errorf("Authorization 错误: %q", r.Header.Get("Authorization"))
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("解析请求体失败: %v", err)
		}
		mu.Lock()
		actions = append(actions, action)
		isCreated := created
		mu.Unlock()
		switch action {
		case "DescribeDomainList":
			_, _ = w.Write([]byte(`{"Response":{"DomainList":[{"Domain":"example.com"}]}}`))
		case "DescribeRecordList":
			if isCreated {
				_, _ = w.Write([]byte(`{"Response":{"RecordCountInfo":{"TotalCount":1},"RecordList":[{"RecordId":123,"Type":"A"}]}}`))
			} else {
				_, _ = w.Write([]byte(`{"Response":{"RecordCountInfo":{"TotalCount":0},"RecordList":[]}}`))
			}
		case "CreateRecord":
			if payload["Domain"] != "example.com" || payload["SubDomain"] != "home" ||
				payload["RecordType"] != "A" || payload["RecordLine"] != "默认" ||
				payload["Value"] != "203.0.113.10" || payload["TTL"] != float64(120) {
				t.Errorf("CreateRecord 参数错误: %v", payload)
			}
			mu.Lock()
			created = true
			mu.Unlock()
			_, _ = w.Write([]byte(`{"Response":{"RecordId":123}}`))
		case "ModifyRecord":
			if payload["RecordId"] != float64(123) || payload["Value"] != "203.0.113.20" ||
				payload["TTL"] != float64(120) {
				t.Errorf("ModifyRecord 参数错误: %v", payload)
			}
			_, _ = w.Write([]byte(`{"Response":{"RecordId":123}}`))
		default:
			t.Errorf("未知 Action: %s", action)
			http.Error(w, "unknown", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	p := &tencentCloudProvider{endpoint: srv.URL, client: srv.Client()}
	cfg := ProviderConfig{ID: "p1", Provider: "tencentcloud", AccessKeyID: "sid", AccessKeySecret: "skey"}
	ctx := context.Background()
	if err := p.Update(ctx, cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.10", TTL: 120}); err != nil {
		t.Fatalf("首次 Update 失败: %v", err)
	}
	if err := p.Update(ctx, cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.20", TTL: 120}); err != nil {
		t.Fatalf("二次 Update 失败: %v", err)
	}
	mu.Lock()
	gotActions := append([]string(nil), actions...)
	mu.Unlock()
	want := []string{"DescribeDomainList", "DescribeRecordList", "CreateRecord", "DescribeDomainList", "DescribeRecordList", "ModifyRecord"}
	if strings.Join(gotActions, ",") != strings.Join(want, ",") {
		t.Fatalf("Action 序列 = %v, want %v", gotActions, want)
	}
}

// TestTencentCloudError 验证响应 Error 结构被转换为错误且不含密钥。
func TestTencentCloudError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"Response":{"Error":{"Code":"AuthFailure.SignatureFailure","Message":"bad sign"}}}`))
	}))
	defer srv.Close()
	p := &tencentCloudProvider{endpoint: srv.URL, client: srv.Client()}
	cfg := ProviderConfig{ID: "p1", Provider: "tencentcloud", AccessKeyID: "sid", AccessKeySecret: "very-secret"}
	err := p.Update(context.Background(), cfg, Record{Type: "A", Domain: "home.example.com", IP: "203.0.113.1"})
	if err == nil || !strings.Contains(err.Error(), "AuthFailure.SignatureFailure") {
		t.Fatalf("应返回服务商错误码，got %v", err)
	}
	if strings.Contains(err.Error(), "very-secret") {
		t.Fatal("错误信息不应包含密钥")
	}
}
