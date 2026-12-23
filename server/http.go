package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// httpHandler 提供 ffos 应用的全部 HTTP 路由：/api/* 与静态页面。
type httpHandler struct {
	cfgStore *ConfigStore
	sched    *Scheduler
	logs     *LogBuffer
	static   http.Handler
}

// newHandler 构建 HTTP 处理器；uiDir 为前端目录（相对应用工作目录）。
func newHandler(cfgStore *ConfigStore, sched *Scheduler, logs *LogBuffer, uiDir string) http.Handler {
	if uiDir == "" {
		uiDir = "ui"
	}
	h := &httpHandler{
		cfgStore: cfgStore,
		sched:    sched,
		logs:     logs,
		static:   http.FileServer(http.Dir(uiDir)),
	}
	return withRequestLog(h)
}

// writeJSON 输出 JSON 响应；序列化失败时返回统一的 500 错误信封。
func writeJSON(w http.ResponseWriter, status int, v any) {
	byt, err := json.Marshal(v)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "响应序列化失败")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(byt)
}

// writeError 输出统一错误信封 {"error":{"code":"...","message":"..."}}。
func writeError(w http.ResponseWriter, status int, code, message string) {
	byt, err := json.Marshal(map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
	if err != nil {
		byt = []byte(`{"error":{"code":"internal_error","message":"响应序列化失败"}}`)
		status = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(byt)
}

// readJSON 读取并解码请求体，限制最大 1 MiB，且拒绝多余尾随内容。
func readJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxProviderConfigBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("请求体包含多余内容")
	}
	return nil
}

// requireMethod 校验请求方法；不匹配时写入 405 JSON 错误并返回 false。
func requireMethod(w http.ResponseWriter, r *http.Request, methods ...string) bool {
	for _, m := range methods {
		if r.Method == m {
			return true
		}
	}
	w.Header().Set("Allow", strings.Join(methods, ", "))
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "不支持的请求方法")
	return false
}

// ServeHTTP 按路径前缀区分 API 与静态文件。
func (h *httpHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
		h.serveAPI(w, r)
		return
	}
	h.static.ServeHTTP(w, r)
}

// serveAPI 分发 /api/* 请求。
func (h *httpHandler) serveAPI(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/health":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	case "/api/config":
		switch r.Method {
		case http.MethodGet:
			h.getConfig(w, r)
		case http.MethodPut:
			h.putConfig(w, r)
		default:
			w.Header().Set("Allow", "GET, PUT")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "不支持的请求方法")
		}
	case "/api/interfaces":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		h.getInterfaces(w, r)
	case "/api/sync":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		h.sched.Trigger(true)
		writeJSON(w, http.StatusAccepted, map[string]bool{"accepted": true})
	case "/api/status":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		writeJSON(w, http.StatusOK, h.sched.Status())
	case "/api/logs":
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"logs": h.logs.Entries()})
		case http.MethodDelete:
			h.logs.Clear()
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, DELETE")
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "不支持的请求方法")
		}
	default:
		writeError(w, http.StatusNotFound, "not_found", "接口不存在")
	}
}

// getConfig 返回脱敏后的当前配置。
func (h *httpHandler) getConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.cfgStore.Load()
	if err != nil {
		h.logs.Add("error", "读取配置失败: %v", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "读取配置失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": MaskSecrets(cfg)})
}

// putConfig 合并密钥、校验并保存配置，随后更新调度器并触发强制同步。
func (h *httpHandler) putConfig(w http.ResponseWriter, r *http.Request) {
	var req Config
	if err := readJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "请求 JSON 解析失败: "+sanitizeProviderMessage(err.Error()))
		return
	}
	old, err := h.cfgStore.Load()
	if err != nil {
		// 旧配置损坏时允许通过提交新配置恢复，但要保留日志提示。
		h.logs.Add("warn", "读取旧配置失败，按空配置合并: %v", err)
		old = DefaultConfig()
	}
	merged := MergeSecrets(req, old)
	normalizeConfig(&merged)
	for i := range merged.Providers {
		if merged.Providers[i].ID != "" {
			continue
		}
		id, err := GenerateProviderID()
		if err != nil {
			h.logs.Add("error", "生成服务商 ID 失败: %v", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "生成服务商 ID 失败")
			return
		}
		merged.Providers[i].ID = id
	}
	if err := ValidateConfig(merged); err != nil {
		writeError(w, http.StatusBadRequest, "validation_failed", err.Error())
		return
	}
	if err := h.cfgStore.Save(merged); err != nil {
		h.logs.Add("error", "保存配置失败: %v", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "保存配置失败")
		return
	}
	h.sched.UpdateConfig(merged)
	writeJSON(w, http.StatusOK, map[string]any{"config": MaskSecrets(merged)})
}

// getInterfaces 返回可供页面选择的网卡与地址列表。
func (h *httpHandler) getInterfaces(w http.ResponseWriter, r *http.Request) {
	ifaces, err := ListInterfaces()
	if err != nil {
		h.logs.Add("error", "读取网卡列表失败: %v", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "读取网卡列表失败")
		return
	}
	if ifaces == nil {
		ifaces = []InterfaceInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"interfaces": ifaces})
}

// statusRecorder 记录响应状态码，供请求日志中间件使用。
type statusRecorder struct {
	http.ResponseWriter
	status int
}

// WriteHeader 记录状态码并转发。
func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Write 转发响应体；未显式写状态码时按 200 记录。
func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// withRequestLog 为 API 请求输出标准日志（不记录请求体与密钥），业务日志由 LogBuffer 负责。
func withRequestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		user := r.Header.Get("X-Ffos-User")
		if user == "" {
			user = "-"
		}
		log.Printf("http %s %s %d %s user=%s", r.Method, r.URL.Path, status, time.Since(start).Round(time.Millisecond), user)
	})
}
