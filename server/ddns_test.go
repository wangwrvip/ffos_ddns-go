package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// mockProvider 是测试用的 DNSProvider，可记录调用、注入失败与阻塞。
type mockProvider struct {
	mu        sync.Mutex
	calls     []Record
	callIDs   []string
	failIDs   map[string]bool
	failFirst int
	block     chan struct{}
	active    int
	maxActive int
}

// Update 记录本次调用并按配置模拟失败或阻塞。
func (m *mockProvider) Update(ctx context.Context, cfg ProviderConfig, record Record) error {
	m.mu.Lock()
	m.calls = append(m.calls, record)
	m.callIDs = append(m.callIDs, cfg.ID)
	callNo := len(m.calls)
	m.active++
	if m.active > m.maxActive {
		m.maxActive = m.active
	}
	block := m.block
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.active--
		m.mu.Unlock()
	}()
	if block != nil {
		<-block
	}
	if m.failIDs[cfg.ID] {
		return errors.New("mock provider failure")
	}
	if callNo <= m.failFirst {
		return errors.New("mock provider failure")
	}
	return nil
}

// snapshot 返回调用记录的并发安全副本与最大并发数。
func (m *mockProvider) snapshot() (calls []Record, callIDs []string, maxActive int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Record(nil), m.calls...), append([]string(nil), m.callIDs...), m.maxActive
}

// activeCount 返回当前执行中的 Update 数量。
func (m *mockProvider) activeCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

// simpleProviderConfig 返回测试用单服务商配置。
func simpleProviderConfig(id, provider string) ProviderConfig {
	return ProviderConfig{
		ID:              id,
		Provider:        provider,
		AccessKeyID:     "id",
		AccessKeySecret: "secret",
		IPv4: IPConfig{
			Enable:  true,
			GetType: "netInterface",
			Domains: []string{"home.example.com"},
		},
	}
}

// newTestScheduler 创建注入了模拟检测与模拟服务商的调度器。
func newTestScheduler(cfg Config, provider DNSProvider, detect func(family IPFamily) (string, error)) (*Scheduler, *LogBuffer) {
	logs := NewLogBuffer(100)
	s := NewScheduler(cfg, logs, nil)
	s.providerFactory = func(name string) (DNSProvider, error) { return provider, nil }
	s.detectFunc = func(ctx context.Context, family IPFamily, conf IPConfig, client *http.Client, logf func(level, format string, args ...any)) (string, error) {
		return detect(family)
	}
	return s, logs
}

// waitFor 轮询条件直到满足或超时，避免对调度时序做脆弱假设。
func waitFor(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", msg)
}

// TestSchedulerRunsOnStart 验证调度器启动后立即执行一轮并更新状态与日志。
func TestSchedulerRunsOnStart(t *testing.T) {
	provider := &mockProvider{}
	cfg := Config{IntervalSeconds: 3600, Providers: []ProviderConfig{simpleProviderConfig("p1", "alidns")}}
	s, logs := newTestScheduler(cfg, provider, func(IPFamily) (string, error) { return "203.0.113.1", nil })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Start(ctx)
	}()
	waitFor(t, 2*time.Second, func() bool {
		calls, _, _ := provider.snapshot()
		return len(calls) == 1
	}, "启动后应执行一轮同步")
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后调度器未退出")
	}

	_, _, _ = logs, provider, s
	calls, callIDs, _ := provider.snapshot()
	if len(calls) != 1 || callIDs[0] != "p1" || calls[0].Type != "A" || calls[0].IP != "203.0.113.1" {
		t.Fatalf("调用记录不符合预期: calls=%+v ids=%v", calls, callIDs)
	}
	status := s.Status()
	if status.Running {
		t.Fatal("调度器退出后 Running 应为 false")
	}
	if len(status.Providers) != 1 || !status.Providers[0].OK || status.Providers[0].IPv4 != "203.0.113.1" {
		t.Fatalf("状态不符合预期: %+v", status.Providers)
	}
	found := false
	for _, entry := range logs.Entries() {
		if strings.Contains(entry.Message, "更新成功") {
			found = true
		}
	}
	if !found {
		t.Fatal("日志中应包含更新成功记录")
	}
}

// TestSkipUnchangedAndForce 验证地址未变化跳过服务商调用，force 时强制调用。
func TestSkipUnchangedAndForce(t *testing.T) {
	provider := &mockProvider{}
	detectCalls := 0
	cfg := Config{IntervalSeconds: 300, Providers: []ProviderConfig{simpleProviderConfig("p1", "alidns")}}
	s, _ := newTestScheduler(cfg, provider, func(IPFamily) (string, error) {
		detectCalls++
		return "203.0.113.1", nil
	})
	ctx := context.Background()
	s.RunOnce(ctx, false)
	s.RunOnce(ctx, false)
	if calls, _, _ := provider.snapshot(); len(calls) != 1 {
		t.Fatalf("地址未变化不应重复调用服务商，calls=%d", len(calls))
	}
	s.RunOnce(ctx, true)
	if calls, _, _ := provider.snapshot(); len(calls) != 2 {
		t.Fatalf("force 应强制调用服务商，calls=%d", len(calls))
	}
	if detectCalls != 3 {
		t.Fatalf("detectCalls = %d, want 3", detectCalls)
	}
}

// TestFailureRetriesNextRound 验证首次失败后清缓存并在下一轮自动重试成功。
func TestFailureRetriesNextRound(t *testing.T) {
	provider := &mockProvider{failFirst: 1}
	cfg := Config{IntervalSeconds: 300, Providers: []ProviderConfig{simpleProviderConfig("p1", "alidns")}}
	s, logs := newTestScheduler(cfg, provider, func(IPFamily) (string, error) { return "203.0.113.1", nil })
	ctx := context.Background()
	s.RunOnce(ctx, false)
	st := s.Status().Providers[0]
	if st.OK {
		t.Fatal("首轮失败后 OK 应为 false")
	}
	if !strings.Contains(st.Message, "更新失败") {
		t.Fatalf("失败信息缺失: %q", st.Message)
	}
	s.RunOnce(ctx, false)
	if calls, _, _ := provider.snapshot(); len(calls) != 2 {
		t.Fatalf("失败后下一轮应重试，calls=%d", len(calls))
	}
	st = s.Status().Providers[0]
	if !st.OK || st.Message != "同步完成" {
		t.Fatalf("重试成功后状态不符合预期: %+v", st)
	}
	found := false
	for _, entry := range logs.Entries() {
		if entry.Level == "error" && strings.Contains(entry.Message, "更新失败") {
			found = true
		}
	}
	if !found {
		t.Fatal("失败日志缺失")
	}
}

// TestProviderIsolation 验证一个服务商失败不影响另一个服务商。
func TestProviderIsolation(t *testing.T) {
	provider := &mockProvider{failIDs: map[string]bool{"p1": true}}
	cfg := Config{IntervalSeconds: 300, Providers: []ProviderConfig{
		simpleProviderConfig("p1", "alidns"),
		simpleProviderConfig("p2", "cloudflare"),
	}}
	s, _ := newTestScheduler(cfg, provider, func(IPFamily) (string, error) { return "203.0.113.1", nil })
	s.RunOnce(context.Background(), false)
	calls, ids, _ := provider.snapshot()
	if len(calls) != 2 || ids[0] != "p1" || ids[1] != "p2" {
		t.Fatalf("两个服务商都应被调用: ids=%v", ids)
	}
	status := s.Status()
	if len(status.Providers) != 2 {
		t.Fatalf("状态数量 = %d, want 2", len(status.Providers))
	}
	if status.Providers[0].OK || !status.Providers[1].OK {
		t.Fatalf("状态隔离失败: %+v", status.Providers)
	}
}

// TestUpdateConfig 验证配置更新后间隔生效并触发一次强制同步。
func TestUpdateConfig(t *testing.T) {
	provider := &mockProvider{}
	s, _ := newTestScheduler(Config{IntervalSeconds: 3600, Providers: []ProviderConfig{}}, provider,
		func(IPFamily) (string, error) { return "203.0.113.1", nil })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Start(ctx)
	}()
	waitFor(t, 2*time.Second, func() bool { return s.Status().Running }, "调度器应进入运行状态")

	newCfg := Config{IntervalSeconds: 60, Providers: []ProviderConfig{simpleProviderConfig("p1", "alidns")}}
	s.UpdateConfig(newCfg)
	waitFor(t, 2*time.Second, func() bool {
		calls, _, _ := provider.snapshot()
		return len(calls) == 1
	}, "UpdateConfig 后应触发同步")
	if got := s.Status().IntervalSeconds; got != 60 {
		t.Fatalf("IntervalSeconds = %d, want 60", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后调度器未退出")
	}
}

// TestNoOverlap 验证并发 RunOnce 不会重叠执行。
func TestNoOverlap(t *testing.T) {
	release := make(chan struct{})
	provider := &mockProvider{block: release}
	cfg := Config{IntervalSeconds: 300, Providers: []ProviderConfig{simpleProviderConfig("p1", "alidns")}}
	s, _ := newTestScheduler(cfg, provider, func(IPFamily) (string, error) { return "203.0.113.1", nil })

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.RunOnce(context.Background(), true)
		}()
	}
	waitFor(t, 2*time.Second, func() bool { return provider.activeCount() == 1 }, "第一轮应进入执行")
	time.Sleep(30 * time.Millisecond)
	if _, _, maxActive := provider.snapshot(); maxActive != 1 {
		t.Fatalf("出现重叠执行: maxActive=%d", maxActive)
	}
	close(release)
	wg.Wait()
	calls, _, maxActive := provider.snapshot()
	if len(calls) != 2 || maxActive != 1 {
		t.Fatalf("calls=%d maxActive=%d", len(calls), maxActive)
	}
}

// TestResolveZoneLongestMatch 验证最长后缀 zone 匹配与 rr 拆分。
func TestResolveZoneLongestMatch(t *testing.T) {
	zone, rr, err := resolveZone("home.sub.example.com", []string{"com", "example.com", "sub.example.com"})
	if err != nil || zone != "sub.example.com" || rr != "home" {
		t.Fatalf("resolveZone = (%q,%q,%v)", zone, rr, err)
	}
	zone, rr, err = resolveZone("Example.COM.", []string{"example.com"})
	if err != nil || zone != "example.com" || rr != "@" {
		t.Fatalf("根域名解析 = (%q,%q,%v)", zone, rr, err)
	}
	if _, _, err := resolveZone("missing.other.org", []string{"example.com"}); err == nil {
		t.Fatal("未命中 zone 应返回错误")
	}
}
