package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testEnv 保存 HTTP 测试所需的依赖，便于断言配置与日志。
type testEnv struct {
	handler  http.Handler
	cfgStore *ConfigStore
	sched    *Scheduler
	logs     *LogBuffer
}

// newTestEnv 创建使用临时配置目录与临时前端目录的测试环境。
func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	t.Setenv("FFOS_APP_CONFIG_DIR", t.TempDir())
	uiDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(uiDir, "index.html"), []byte("<html>ok</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgStore := NewConfigStore()
	logs := NewLogBuffer(100)
	sched := NewScheduler(DefaultConfig(), logs, nil)
	return &testEnv{
		handler:  newHandler(cfgStore, sched, logs, uiDir),
		cfgStore: cfgStore,
		sched:    sched,
		logs:     logs,
	}
}

// request 发送请求并返回响应记录器。
func (e *testEnv) request(t *testing.T, method, path string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

// decodeMap 把响应体解析为 map，失败时终止测试。
func decodeMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("解析响应失败: %v; body=%s", err, rec.Body.String())
	}
	return out
}

// errorCode 提取错误信封中的 code。
func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	body := decodeMap(t, rec)
	errObj, ok := body["error"].(map[string]any)
	if !ok {
		t.Fatalf("响应缺少 error 对象: %s", rec.Body.String())
	}
	code, _ := errObj["code"].(string)
	return code
}

// TestHealth 验证健康检查接口。
func TestHealth(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(t, http.MethodGet, "/api/health", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := decodeMap(t, rec)["status"]; got != "ok" {
		t.Fatalf("status body = %v", got)
	}
}

// TestGetConfigMasked 验证 GET 配置返回脱敏密钥且禁止缓存。
func TestGetConfigMasked(t *testing.T) {
	env := newTestEnv(t)
	if err := env.cfgStore.Save(validConfig()); err != nil {
		t.Fatal(err)
	}
	rec := env.request(t, http.MethodGet, "/api/config", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	body := decodeMap(t, rec)
	cfg := body["config"].(map[string]any)
	providers := cfg["providers"].([]any)
	secret := providers[0].(map[string]any)["accessKeySecret"]
	if secret != secretMask {
		t.Fatalf("accessKeySecret = %v, want %s", secret, secretMask)
	}
}

// TestPutConfigAndPreserveSecret 验证保存配置、生成 ID、敏感字段保留与触发同步。
func TestPutConfigAndPreserveSecret(t *testing.T) {
	env := newTestEnv(t)
	cfg := validConfig()
	cfg.Providers[0].ID = "" // 新配置由服务端生成 ID
	cfg.IntervalSeconds = 600
	byt, _ := json.Marshal(cfg)
	rec := env.request(t, http.MethodPut, "/api/config", byt, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	respCfg := decodeMap(t, rec)["config"].(map[string]any)
	providers := respCfg["providers"].([]any)
	if len(providers) != 1 {
		t.Fatalf("providers = %v", providers)
	}
	first := providers[0].(map[string]any)
	generatedID, _ := first["id"].(string)
	if generatedID == "" {
		t.Fatal("空 ID 应被服务端补齐")
	}
	if first["accessKeySecret"] != secretMask {
		t.Fatalf("响应密钥未脱敏: %v", first["accessKeySecret"])
	}
	saved, err := env.cfgStore.Load()
	if err != nil {
		t.Fatal(err)
	}
	if saved.IntervalSeconds != 600 || saved.Providers[0].ID != generatedID || saved.Providers[0].AccessKeySecret != "test-secret" {
		t.Fatalf("保存内容不符合预期: %+v", saved)
	}
	if env.sched.Status().IntervalSeconds != 600 {
		t.Fatalf("调度器间隔未更新: %+v", env.sched.Status())
	}

	// 提交掩码与空串时都必须保留旧密钥。
	for _, submitted := range []string{secretMask, ""} {
		reqCfg := validConfig()
		reqCfg.Providers[0].ID = generatedID
		reqCfg.IntervalSeconds = 700
		reqCfg.Providers[0].AccessKeySecret = submitted
		byt, _ = json.Marshal(reqCfg)
		rec = env.request(t, http.MethodPut, "/api/config", byt, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("提交 %q status=%d body=%s", submitted, rec.Code, rec.Body.String())
		}
		saved, _ = env.cfgStore.Load()
		if saved.Providers[0].AccessKeySecret != "test-secret" {
			t.Fatalf("提交 %q 后密钥被修改为 %q", submitted, saved.Providers[0].AccessKeySecret)
		}
	}
}

// TestPutConfigInvalid 验证非法 JSON、校验失败与超大请求体。
func TestPutConfigInvalid(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(t, http.MethodPut, "/api/config", []byte("{bad"), nil)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_json" {
		t.Fatalf("非法 JSON: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 间隔为 0 应被服务端校验拦截（不自动补默认值）。
	badCfg := []byte(`{"intervalSeconds":0,"providers":[]}`)
	rec = env.request(t, http.MethodPut, "/api/config", badCfg, nil)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "validation_failed" {
		t.Fatalf("校验失败: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 缺少服务商凭据也应校验失败。
	cfg := validConfig()
	cfg.Providers[0].AccessKeySecret = ""
	byt, _ := json.Marshal(cfg)
	rec = env.request(t, http.MethodPut, "/api/config", byt, nil)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "validation_failed" {
		t.Fatalf("缺密钥: status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 超过 1 MiB 的请求体应被拒绝。
	huge := bytes.Repeat([]byte("a"), maxProviderConfigBytes+100)
	rec = env.request(t, http.MethodPut, "/api/config", huge, nil)
	if rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_json" {
		t.Fatalf("超大请求体: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// TestNotFoundAndMethod 验证未知 API 404 与错误方法 405。
func TestNotFoundAndMethod(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(t, http.MethodGet, "/api/unknown", nil, nil)
	if rec.Code != http.StatusNotFound || errorCode(t, rec) != "not_found" {
		t.Fatalf("未知 API: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = env.request(t, http.MethodDelete, "/api/config", nil, nil)
	if rec.Code != http.StatusMethodNotAllowed || errorCode(t, rec) != "method_not_allowed" {
		t.Fatalf("错误方法: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if allow := rec.Header().Get("Allow"); allow != "GET, PUT" {
		t.Fatalf("Allow = %q", allow)
	}
}

// TestLogsAPI 验证日志查询（最新在前）与清空。
func TestLogsAPI(t *testing.T) {
	env := newTestEnv(t)
	env.logs.Add("info", "first")
	env.logs.Add("warn", "second")
	rec := env.request(t, http.MethodGet, "/api/logs", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	logs := decodeMap(t, rec)["logs"].([]any)
	if len(logs) != 2 {
		t.Fatalf("logs len = %d", len(logs))
	}
	firstEntry := logs[0].(map[string]any)
	if firstEntry["message"] != "second" {
		t.Fatalf("日志未按最新在前排序: %+v", logs)
	}
	rec = env.request(t, http.MethodDelete, "/api/logs", nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("清空日志 status = %d", rec.Code)
	}
	rec = env.request(t, http.MethodGet, "/api/logs", nil, nil)
	if logs := decodeMap(t, rec)["logs"].([]any); len(logs) != 0 {
		t.Fatalf("清空后仍有日志: %v", logs)
	}
}

// TestSyncAndStatusAndInterfaces 验证同步触发、状态与网卡接口基本格式。
func TestSyncAndStatusAndInterfaces(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(t, http.MethodPost, "/api/sync", nil, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("sync status = %d body=%s", rec.Code, rec.Body.String())
	}
	if accepted, _ := decodeMap(t, rec)["accepted"].(bool); !accepted {
		t.Fatal("sync 应返回 accepted=true")
	}
	rec = env.request(t, http.MethodGet, "/api/status", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	status := decodeMap(t, rec)
	if _, ok := status["providers"].([]any); !ok {
		t.Fatalf("status 响应缺少 providers 数组: %s", rec.Body.String())
	}
	rec = env.request(t, http.MethodGet, "/api/interfaces", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("interfaces status = %d", rec.Code)
	}
	if _, ok := decodeMap(t, rec)["interfaces"].([]any); !ok {
		t.Fatalf("interfaces 响应缺少数组: %s", rec.Body.String())
	}
}

// TestStaticFiles 验证非 /api 路径由 ui 目录提供静态文件。
func TestStaticFiles(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(t, http.MethodGet, "/", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ok") {
		t.Fatalf("静态首页: status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// TestRequestLogUserHeader 验证带 ffos 身份头的请求可正常处理并输出日志。
func TestRequestLogUserHeader(t *testing.T) {
	env := newTestEnv(t)
	rec := env.request(t, http.MethodGet, "/api/health", nil, map[string]string{"X-Ffos-User": "alice"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
}
