package main

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ProviderStatus 是单个服务商最近一次同步的状态摘要。
type ProviderStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Provider  string `json:"provider"`
	LastRunAt string `json:"lastRunAt"`
	OK        bool   `json:"ok"`
	IPv4      string `json:"ipv4"`
	IPv6      string `json:"ipv6"`
	Message   string `json:"message"`
}

// StatusResponse 是 GET /api/status 的响应数据。
type StatusResponse struct {
	Running         bool             `json:"running"`
	IntervalSeconds int              `json:"intervalSeconds"`
	LastRunAt       string           `json:"lastRunAt"`
	NextRunAt       string           `json:"nextRunAt"`
	Providers       []ProviderStatus `json:"providers"`
}

// detectIPFunc 是 IP 检测函数类型，便于调度器测试注入模拟实现。
type detectIPFunc func(ctx context.Context, family IPFamily, conf IPConfig, client *http.Client, logf func(level, format string, args ...any)) (string, error)

// Scheduler 负责定时同步、手动触发、服务商状态与最近成功 IP 缓存。
type Scheduler struct {
	mu              sync.RWMutex
	cfg             Config
	logs            *LogBuffer
	client          *http.Client
	providerFactory func(name string) (DNSProvider, error)
	detectFunc      detectIPFunc
	status          map[string]ProviderStatus
	lastSuccess     map[string]string
	lastRunAt       time.Time
	nextRunAt       time.Time
	running         bool

	// runMu 保证同一时刻最多执行一轮 RunOnce。
	runMu sync.Mutex
	// triggerCh 通知调度循环有手动同步/配置变更触发（容量 1，自动合并）。
	triggerCh chan struct{}
	// pendingMu 保护 pendingForce，避免多次触发丢失 force 语义。
	pendingMu    sync.Mutex
	pendingForce bool
}

// NewScheduler 创建调度器；cfg 会被深拷贝，logs/client 为空时使用默认值。
func NewScheduler(cfg Config, logs *LogBuffer, client *http.Client) *Scheduler {
	if logs == nil {
		logs = NewLogBuffer(100)
	}
	if client == nil {
		client = defaultProviderHTTPClient
	}
	return &Scheduler{
		cfg:             cloneConfig(cfg),
		logs:            logs,
		client:          client,
		providerFactory: NewProvider,
		detectFunc:      DetectIP,
		status:          make(map[string]ProviderStatus),
		lastSuccess:     make(map[string]string),
		triggerCh:       make(chan struct{}, 1),
	}
}

// effectiveInterval 返回合法的同步间隔秒数，异常值回退默认 300。
func effectiveInterval(seconds int) int {
	if seconds < 1 || seconds > 65535 {
		return defaultIntervalSeconds
	}
	return seconds
}

// interval 返回当前同步间隔。
func (s *Scheduler) interval() time.Duration {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return time.Duration(effectiveInterval(s.cfg.IntervalSeconds)) * time.Second
}

// formatRFC3339 格式化时间为 RFC3339；零值返回空串。
func formatRFC3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

// providerDisplayName 返回服务商配置的显示名称，未命名时回退服务商类型名称。
func providerDisplayName(p ProviderConfig) string {
	if strings.TrimSpace(p.Name) != "" {
		return strings.TrimSpace(p.Name)
	}
	if name, ok := supportedProviders[p.Provider]; ok {
		return name
	}
	return p.Provider
}

// lastSuccessKey 生成最近成功更新缓存的键。
func lastSuccessKey(providerID, recordType, domain string) string {
	return providerID + "|" + recordType + "|" + normalizeDomain(domain)
}

// Start 启动调度循环：先立即执行一轮，再按当前间隔循环；ctx 取消后退出。
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	s.running = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
	}()

	s.RunOnce(ctx, false)
	timer := time.NewTimer(s.interval())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.RunOnce(ctx, false)
			timer.Reset(s.interval())
		case <-s.triggerCh:
			s.pendingMu.Lock()
			force := s.pendingForce
			s.pendingForce = false
			s.pendingMu.Unlock()
			s.RunOnce(ctx, force)
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(s.interval())
		}
	}
}

// Trigger 异步请求执行一轮同步；多次触发会合并，force 为真时忽略地址未变化跳过逻辑。
func (s *Scheduler) Trigger(force bool) {
	s.pendingMu.Lock()
	s.pendingForce = s.pendingForce || force
	s.pendingMu.Unlock()
	select {
	case s.triggerCh <- struct{}{}:
	default:
	}
}

// UpdateConfig 替换配置、清空最近成功缓存并立即触发一次强制同步。
func (s *Scheduler) UpdateConfig(cfg Config) {
	cloned := cloneConfig(cfg)
	s.mu.Lock()
	s.cfg = cloned
	s.lastSuccess = make(map[string]string)
	s.mu.Unlock()
	s.logs.Add("info", "配置已更新：同步间隔 %d 秒，服务商 %d 条，将立即同步", effectiveInterval(cfg.IntervalSeconds), len(cfg.Providers))
	s.Trigger(true)
}

// Status 返回当前调度状态的副本。
func (s *Scheduler) Status() StatusResponse {
	s.mu.RLock()
	defer s.mu.RUnlock()
	resp := StatusResponse{
		Running:         s.running,
		IntervalSeconds: effectiveInterval(s.cfg.IntervalSeconds),
		LastRunAt:       formatRFC3339(s.lastRunAt),
		NextRunAt:       formatRFC3339(s.nextRunAt),
		Providers:       make([]ProviderStatus, 0, len(s.cfg.Providers)),
	}
	for _, pcfg := range s.cfg.Providers {
		st, ok := s.status[pcfg.ID]
		if !ok {
			st = ProviderStatus{ID: pcfg.ID, Provider: pcfg.Provider}
		}
		st.Name = providerDisplayName(pcfg)
		st.Provider = pcfg.Provider
		resp.Providers = append(resp.Providers, st)
	}
	return resp
}

// clearLastSuccess 删除指定服务商、记录类型、域名集合的最近成功缓存，用于失败重试。
func (s *Scheduler) clearLastSuccess(providerID, recordType string, domains []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, domain := range domains {
		delete(s.lastSuccess, lastSuccessKey(providerID, recordType, domain))
	}
}

// RunOnce 同步执行一轮：按配置顺序逐个服务商处理 IPv4/IPv6 与域名。
// 同一时刻只允许一轮执行；任何单个服务商/域名失败都不会中断其它项。
func (s *Scheduler) RunOnce(ctx context.Context, force bool) {
	if ctx.Err() != nil {
		return
	}
	s.runMu.Lock()
	defer s.runMu.Unlock()

	start := time.Now()
	s.mu.Lock()
	s.lastRunAt = start
	cfg := cloneConfig(s.cfg)
	s.mu.Unlock()

	for _, pcfg := range cfg.Providers {
		if ctx.Err() != nil {
			break
		}
		s.runProvider(ctx, pcfg, force)
	}

	s.mu.Lock()
	s.nextRunAt = time.Now().Add(time.Duration(effectiveInterval(cfg.IntervalSeconds)) * time.Second)
	s.mu.Unlock()
}

// runProvider 执行单个服务商配置的同步并更新状态。
func (s *Scheduler) runProvider(ctx context.Context, pcfg ProviderConfig, force bool) {
	name := providerDisplayName(pcfg)
	s.mu.RLock()
	prev, ok := s.status[pcfg.ID]
	s.mu.RUnlock()
	st := ProviderStatus{ID: pcfg.ID, Name: name, Provider: pcfg.Provider, OK: true}
	if ok {
		// 保留最近成功检测到的地址，检测失败时状态中仍可看到上次值。
		st.IPv4 = prev.IPv4
		st.IPv6 = prev.IPv6
	}

	provider, err := s.providerFactory(pcfg.Provider)
	if err != nil {
		st.OK = false
		st.Message = err.Error()
		st.LastRunAt = time.Now().Format(time.RFC3339)
		s.logs.Add("error", "%s: %v", name, err)
		s.mu.Lock()
		s.status[pcfg.ID] = st
		s.mu.Unlock()
		return
	}

	var messages []string
	processFamily := func(family IPFamily, ipCfg IPConfig, recordType string) {
		if !ipCfg.Enable || len(ipCfg.Domains) == 0 {
			return
		}
		ip, err := s.detectFunc(ctx, family, ipCfg, s.client, s.logs.Add)
		if err != nil {
			msg := fmt.Sprintf("%s 获取失败: %v", family, err)
			messages = append(messages, msg)
			st.OK = false
			s.logs.Add("error", "%s %s", name, msg)
			s.clearLastSuccess(pcfg.ID, recordType, ipCfg.Domains)
			return
		}
		if family == FamilyIPv4 {
			st.IPv4 = ip
		} else {
			st.IPv6 = ip
		}
		for _, rawDomain := range ipCfg.Domains {
			domain := normalizeDomain(rawDomain)
			if domain == "" {
				continue
			}
			key := lastSuccessKey(pcfg.ID, recordType, domain)
			if !force {
				s.mu.RLock()
				prevIP := s.lastSuccess[key]
				s.mu.RUnlock()
				if prevIP != "" && prevIP == ip {
					s.logs.Add("info", "%s %s %s 地址未变化（%s），跳过更新", name, recordType, domain, ip)
					continue
				}
			}
			err := provider.Update(ctx, pcfg, Record{Type: recordType, Domain: domain, IP: ip, TTL: pcfg.TTL})
			if err != nil {
				msg := fmt.Sprintf("%s %s 更新失败: %v", recordType, domain, err)
				messages = append(messages, msg)
				st.OK = false
				s.logs.Add("error", "%s %s", name, msg)
				s.mu.Lock()
				delete(s.lastSuccess, key)
				s.mu.Unlock()
				continue
			}
			s.mu.Lock()
			s.lastSuccess[key] = ip
			s.mu.Unlock()
			s.logs.Add("info", "%s %s %s 更新成功: %s", name, recordType, domain, ip)
		}
	}
	processFamily(FamilyIPv4, pcfg.IPv4, "A")
	processFamily(FamilyIPv6, pcfg.IPv6, "AAAA")

	st.LastRunAt = time.Now().Format(time.RFC3339)
	if st.OK {
		st.Message = "同步完成"
	} else {
		st.Message = strings.Join(messages, "；")
	}
	s.mu.Lock()
	s.status[pcfg.ID] = st
	s.mu.Unlock()
}
