package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// validProviderConfig 返回一条通过校验的最小服务商配置。
func validProviderConfig() ProviderConfig {
	return ProviderConfig{
		ID:              "p1",
		Provider:        "alidns",
		AccessKeyID:     "test-id",
		AccessKeySecret: "test-secret",
		IPv4: IPConfig{
			Enable:       true,
			GetType:      "netInterface",
			NetInterface: "eth0",
			Domains:      []string{"home.example.com"},
		},
		TTL: 600,
	}
}

// validConfig 返回一份通过校验的最小配置。
func validConfig() Config {
	return Config{IntervalSeconds: 300, Providers: []ProviderConfig{validProviderConfig()}}
}

// TestLoadDefault 验证配置不存在时返回默认配置（300 秒、空服务商列表）。
func TestLoadDefault(t *testing.T) {
	t.Setenv("FFOS_APP_CONFIG_DIR", t.TempDir())
	store := NewConfigStore()
	cfg, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.IntervalSeconds != defaultIntervalSeconds || len(cfg.Providers) != 0 {
		t.Fatalf("默认配置不符合预期: %+v", cfg)
	}
}

// TestSaveLoadRoundTrip 验证保存后权限为 0600、目录无残留临时文件、重新加载一致。
func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FFOS_APP_CONFIG_DIR", dir)
	store := NewConfigStore()
	cfg := validConfig()
	cfg.IntervalSeconds = 1200
	cfg.Providers[0].Name = "家庭解析"
	cfg.Providers[0].IPv6 = IPConfig{
		Enable:  true,
		GetType: "url",
		URLs:    []string{"https://ip.example.com/v6"},
		IPv6Reg: "^2409:",
		Domains: []string{"v6.example.com"},
	}
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	path := filepath.Join(dir, "config.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config.json 权限 = %o, want 600", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Fatalf("配置目录存在残留文件: %v", entries)
	}
	loaded, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, cfg) {
		t.Fatalf("加载结果不一致:\n got=%+v\nwant=%+v", loaded, cfg)
	}
}

// TestValidateIntervalBounds 验证同步间隔边界。
func TestValidateIntervalBounds(t *testing.T) {
	for _, value := range []int{1, 300, 65535} {
		cfg := validConfig()
		cfg.IntervalSeconds = value
		if err := ValidateConfig(cfg); err != nil {
			t.Errorf("interval=%d 应通过校验: %v", value, err)
		}
	}
	for _, value := range []int{0, -1, 65536} {
		cfg := validConfig()
		cfg.IntervalSeconds = value
		if err := ValidateConfig(cfg); err == nil {
			t.Errorf("interval=%d 应校验失败", value)
		}
	}
}

// TestValidateDomains 验证域名规范化与非法域名拦截。
func TestValidateDomains(t *testing.T) {
	cfg := validConfig()
	cfg.Providers[0].IPv4.Domains = []string{" Home.Example.COM "}
	if err := ValidateConfig(cfg); err != nil {
		t.Fatalf("合法域名带空白应通过: %v", err)
	}
	// Save 会把域名规范化成小写并去除空白。
	t.Setenv("FFOS_APP_CONFIG_DIR", t.TempDir())
	store := NewConfigStore()
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	loaded, _ := store.Load()
	if got := loaded.Providers[0].IPv4.Domains[0]; got != "home.example.com" {
		t.Fatalf("域名未规范化: %q", got)
	}
	for _, domain := range []string{"bad_domain.com", "localhost", "-bad.com", "bad-.com", "a..b.com"} {
		cfg := validConfig()
		cfg.Providers[0].IPv4.Domains = []string{domain}
		if err := ValidateConfig(cfg); err == nil {
			t.Errorf("非法域名 %q 应校验失败", domain)
		}
	}
	cfg = validConfig()
	cfg.Providers[0].IPv4.Domains = []string{}
	if err := ValidateConfig(cfg); err == nil {
		t.Error("启用 IPv4 但域名为空应校验失败")
	}
}

// TestValidateProviderCredentials 验证 4 家服务商的凭据要求。
func TestValidateProviderCredentials(t *testing.T) {
	cases := []struct {
		provider string
		id       string
		secret   string
		wantErr  bool
	}{
		{"alidns", "", "s", true},
		{"alidns", "id", "", true},
		{"alidns", "id", "s", false},
		{"tencentcloud", "", "s", true},
		{"tencentcloud", "id", "s", false},
		{"huaweicloud", "id", "", true},
		{"huaweicloud", "id", "s", false},
		{"cloudflare", "", "token", false},
		{"cloudflare", "", "", true},
	}
	for _, tc := range cases {
		cfg := validConfig()
		cfg.Providers[0].Provider = tc.provider
		cfg.Providers[0].AccessKeyID = tc.id
		cfg.Providers[0].AccessKeySecret = tc.secret
		err := ValidateConfig(cfg)
		if (err != nil) != tc.wantErr {
			t.Errorf("provider=%s id=%q secret=%q err=%v wantErr=%v", tc.provider, tc.id, tc.secret, err, tc.wantErr)
		}
	}
}

// TestMaskSecrets 验证脱敏只修改副本且空密钥保持为空。
func TestMaskSecrets(t *testing.T) {
	cfg := validConfig()
	cfg.Providers = append(cfg.Providers, ProviderConfig{
		ID: "p2", Provider: "cloudflare", AccessKeySecret: "cf-token",
		IPv4: IPConfig{Enable: true, GetType: "netInterface", Domains: []string{"a.example.com"}},
	})
	masked := MaskSecrets(cfg)
	if masked.Providers[0].AccessKeySecret != secretMask || masked.Providers[1].AccessKeySecret != secretMask {
		t.Fatalf("脱敏失败: %+v", masked.Providers)
	}
	if cfg.Providers[0].AccessKeySecret != "test-secret" || cfg.Providers[1].AccessKeySecret != "cf-token" {
		t.Fatalf("原配置被修改: %+v", cfg.Providers)
	}
	cfg.Providers[0].AccessKeySecret = ""
	if got := MaskSecrets(cfg).Providers[0].AccessKeySecret; got != "" {
		t.Fatalf("空密钥应保持空串，got %q", got)
	}
}

// TestMergeSecrets 验证按 ID 合并密钥：空串与掩码保留旧值，新值覆盖，未知 ID 保持原样。
func TestMergeSecrets(t *testing.T) {
	old := validConfig()
	old.Providers[0].AccessKeySecret = "old-secret"
	old.Providers = append(old.Providers, ProviderConfig{
		ID: "old-only", Provider: "cloudflare", AccessKeySecret: "old-cf",
		IPv4: IPConfig{Enable: true, GetType: "netInterface", Domains: []string{"b.example.com"}},
	})

	for _, submitted := range []string{"", secretMask} {
		req := validConfig()
		req.Providers[0].AccessKeySecret = submitted
		merged := MergeSecrets(req, old)
		if merged.Providers[0].AccessKeySecret != "old-secret" {
			t.Errorf("提交 %q 应保留旧密钥，got %q", submitted, merged.Providers[0].AccessKeySecret)
		}
	}
	req := validConfig()
	req.Providers[0].AccessKeySecret = "new-secret"
	merged := MergeSecrets(req, old)
	if merged.Providers[0].AccessKeySecret != "new-secret" {
		t.Errorf("新密钥应覆盖，got %q", merged.Providers[0].AccessKeySecret)
	}
	req = validConfig()
	req.Providers = append(req.Providers, ProviderConfig{
		ID: "new-id", Provider: "cloudflare", AccessKeySecret: "new-cf",
		IPv4: IPConfig{Enable: true, GetType: "netInterface", Domains: []string{"c.example.com"}},
	})
	merged = MergeSecrets(req, old)
	if merged.Providers[1].AccessKeySecret != "new-cf" {
		t.Errorf("未知 ID 应保持新配置，got %q", merged.Providers[1].AccessKeySecret)
	}
}

// TestValidateMiscAndCorruptFile 验证 TTL、URL、正则、空启用与损坏 JSON 的处理。
func TestValidateMiscAndCorruptFile(t *testing.T) {
	for _, ttl := range []int{0, 1, maxTTL} {
		cfg := validConfig()
		cfg.Providers[0].TTL = ttl
		if err := ValidateConfig(cfg); err != nil {
			t.Errorf("TTL=%d 应通过: %v", ttl, err)
		}
	}
	cfg := validConfig()
	cfg.Providers[0].TTL = maxTTL + 1
	if err := ValidateConfig(cfg); err == nil {
		t.Error("TTL 超上限应失败")
	}

	cfg = validConfig()
	cfg.Providers[0].IPv4 = IPConfig{Enable: true, GetType: "url", URLs: []string{"ftp://example.com/ip"}, Domains: []string{"home.example.com"}}
	if err := ValidateConfig(cfg); err == nil {
		t.Error("非 http(s) URL 应失败")
	}
	cfg = validConfig()
	cfg.Providers[0].IPv4 = IPConfig{Enable: true, GetType: "url", Domains: []string{"home.example.com"}}
	if err := ValidateConfig(cfg); err == nil {
		t.Error("URL 为空应失败")
	}
	cfg = validConfig()
	cfg.Providers[0].IPv6 = IPConfig{Enable: true, GetType: "netInterface", IPv6Reg: "[", Domains: []string{"v6.example.com"}}
	if err := ValidateConfig(cfg); err == nil {
		t.Error("非法 IPv6 正则应失败")
	}
	cfg = validConfig()
	cfg.Providers[0].IPv4.Enable = false
	cfg.Providers[0].IPv6.Enable = false
	if err := ValidateConfig(cfg); err == nil {
		t.Error("未启用任何协议族应失败")
	}

	dir := t.TempDir()
	t.Setenv("FFOS_APP_CONFIG_DIR", dir)
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte("{bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewConfigStore()
	got, err := store.Load()
	if err == nil {
		t.Fatal("损坏 JSON 应返回错误")
	}
	if got.IntervalSeconds != defaultIntervalSeconds {
		t.Fatalf("损坏 JSON 应返回默认配置，got %+v", got)
	}
	byt, _ := os.ReadFile(path)
	if !strings.Contains(string(byt), "{bad json") {
		t.Fatal("Load 不应覆盖损坏文件")
	}
}

// TestGenerateProviderID 验证生成的 ID 长度与唯一性。
func TestGenerateProviderID(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		id, err := GenerateProviderID()
		if err != nil {
			t.Fatalf("GenerateProviderID() error = %v", err)
		}
		if len(id) != 16 {
			t.Fatalf("ID 长度 = %d, want 16: %q", len(id), id)
		}
		if seen[id] {
			t.Fatalf("ID 重复: %s", id)
		}
		seen[id] = true
	}
}
