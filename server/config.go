package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

const (
	// defaultIntervalSeconds 是未配置同步间隔时的默认值（秒），与 fnOS DDNS-GO 默认一致。
	defaultIntervalSeconds = 300
	// maxProviders 限制单个配置中服务商条目数量，防止异常配置占用过多资源。
	maxProviders = 32
	// secretMask 是 API 返回密钥时的固定掩码；提交该值或空串均表示沿用旧密钥。
	secretMask = "******"
	// maxTTL 是允许配置的最大 TTL（秒）。
	maxTTL = 86400
	// maxProviderConfigBytes 是页面提交的配置 JSON 上限（字节）。
	maxProviderConfigBytes = 1 << 20
)

// domainPattern 校验完整域名（如 home.example.com）：标签只允许字母数字与连字符，
// 不允许以连字符开头/结尾，至少包含一个点。
var domainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// supportedProviders 映射服务商标识到页面显示名称。
var supportedProviders = map[string]string{
	"alidns":       "阿里云 DNS",
	"tencentcloud": "腾讯云 DNSPod",
	"cloudflare":   "Cloudflare",
	"huaweicloud":  "华为云 DNS",
}

// Config 是应用持久化的完整配置，对应 $FFOS_APP_CONFIG_DIR/config.json。
type Config struct {
	// IntervalSeconds 是后台同步间隔（秒），范围 1-65535，默认 300。
	IntervalSeconds int `json:"intervalSeconds"`
	// Providers 是服务商配置列表；同一服务商可配置多条。
	Providers []ProviderConfig `json:"providers"`
}

// ProviderConfig 描述一条独立的 DNS 服务商配置。
type ProviderConfig struct {
	// ID 是服务端生成的稳定标识；页面提交空 ID 时由服务端补齐。
	ID string `json:"id"`
	// Name 是可选显示名称；为空时前端显示服务商类型名称。
	Name string `json:"name,omitempty"`
	// Provider 是服务商标识：alidns | tencentcloud | cloudflare | huaweicloud。
	Provider string `json:"provider"`
	// AccessKeyID 是阿里云 AccessKeyId、腾讯云 SecretId 或华为云 AccessKey；Cloudflare 可为空。
	AccessKeyID string `json:"accessKeyId,omitempty"`
	// AccessKeySecret 是服务商密钥或 API Token；持久化保存，API 返回时脱敏。
	AccessKeySecret string `json:"accessKeySecret,omitempty"`
	// IPv4 是 IPv4 获取方式与域名列表。
	IPv4 IPConfig `json:"ipv4"`
	// IPv6 是 IPv6 获取方式与域名列表。
	IPv6 IPConfig `json:"ipv6"`
	// TTL 是记录 TTL（秒）；0 表示使用服务商默认值，允许范围 1-86400。
	TTL int `json:"ttl,omitempty"`
}

// IPConfig 描述某个协议族的 IP 获取方式与域名列表。
type IPConfig struct {
	// Enable 表示是否启用该协议族。
	Enable bool `json:"enable"`
	// GetType 是获取方式：netInterface（网卡）或 url（公网 IP 接口）。
	GetType string `json:"getType,omitempty"`
	// NetInterface 是网卡名；netInterface 模式下为空表示自动选择所有已启用非回环网卡。
	NetInterface string `json:"netInterface,omitempty"`
	// URLs 是 URL 模式下按顺序尝试的公网 IP 接口地址。
	URLs []string `json:"urls,omitempty"`
	// IPv6Reg 仅用于 IPv6：可选匹配正则，未命中时回退首个候选地址。
	IPv6Reg string `json:"ipv6Reg,omitempty"`
	// Domains 是完整域名列表（如 home.example.com）。
	Domains []string `json:"domains,omitempty"`
}

// ConfigStore 负责配置文件的加锁读写；路径在创建时根据环境变量确定。
type ConfigStore struct {
	mu   sync.RWMutex
	path string
}

// configFilePath 根据 FFOS_APP_CONFIG_DIR 计算配置文件路径；
// 未设置时回退到本地开发目录 ./.ffos-dev/config/config.json。
func configFilePath() string {
	if dir := strings.TrimSpace(os.Getenv("FFOS_APP_CONFIG_DIR")); dir != "" {
		return filepath.Join(dir, "config.json")
	}
	return filepath.Join(".ffos-dev", "config", "config.json")
}

// NewConfigStore 创建配置存储实例，读取 FFOS_APP_CONFIG_DIR 决定路径。
func NewConfigStore() *ConfigStore {
	return &ConfigStore{path: configFilePath()}
}

// ConfigFilePath 返回当前实例使用的配置文件绝对路径（若路径为相对则转绝对）。
func (s *ConfigStore) ConfigFilePath() string {
	abs, err := filepath.Abs(s.path)
	if err != nil {
		return s.path
	}
	return abs
}

// DefaultConfig 返回默认配置：同步间隔 300 秒、空服务商列表。
func DefaultConfig() Config {
	return Config{IntervalSeconds: defaultIntervalSeconds, Providers: []ProviderConfig{}}
}

// Load 读取配置文件；文件不存在时返回默认配置且无错误，JSON 损坏时返回默认配置与错误。
func (s *ConfigStore) Load() (Config, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	byt, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return DefaultConfig(), nil
		}
		return DefaultConfig(), fmt.Errorf("读取配置失败: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(byt, &cfg); err != nil {
		return DefaultConfig(), fmt.Errorf("解析配置失败: %w", err)
	}
	// 旧配置可能未写 intervalSeconds，加载时补默认值；显式非法值仍由校验拦截。
	if cfg.IntervalSeconds == 0 {
		cfg.IntervalSeconds = defaultIntervalSeconds
	}
	normalizeConfig(&cfg)
	return cfg, nil
}

// Save 规范化并校验配置后原子写入文件（临时文件 + rename），权限固定为 0600。
func (s *ConfigStore) Save(cfg Config) error {
	normalizeConfig(&cfg)
	if err := ValidateConfig(cfg); err != nil {
		return err
	}
	byt, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}
	byt = append(byt, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "config.json.tmp.*")
	if err != nil {
		return fmt.Errorf("创建临时配置文件失败: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("设置临时配置文件权限失败: %w", err)
	}
	if _, err := tmp.Write(byt); err != nil {
		cleanup()
		return fmt.Errorf("写入临时配置文件失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("同步临时配置文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("关闭临时配置文件失败: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("替换配置文件失败: %w", err)
	}
	return nil
}

// normalizeConfig 就地规范化配置：清理空白、域名转小写并移除空项（不改同步间隔）。
func normalizeConfig(cfg *Config) {
	if cfg.Providers == nil {
		cfg.Providers = []ProviderConfig{}
	}
	for i := range cfg.Providers {
		p := &cfg.Providers[i]
		p.ID = strings.TrimSpace(p.ID)
		p.Name = strings.TrimSpace(p.Name)
		p.Provider = strings.ToLower(strings.TrimSpace(p.Provider))
		p.AccessKeyID = strings.TrimSpace(p.AccessKeyID)
		p.AccessKeySecret = strings.TrimSpace(p.AccessKeySecret)
		if p.IPv4.URLs == nil {
			p.IPv4.URLs = []string{}
		}
		if p.IPv4.Domains == nil {
			p.IPv4.Domains = []string{}
		}
		if p.IPv6.URLs == nil {
			p.IPv6.URLs = []string{}
		}
		if p.IPv6.Domains == nil {
			p.IPv6.Domains = []string{}
		}
		normalizeIPConfig(&p.IPv4, false)
		normalizeIPConfig(&p.IPv6, true)
	}
}

// normalizeIPConfig 规范化单个协议族配置；allowRegex 为 false 时清空 IPv4 的 IPv6Reg。
func normalizeIPConfig(ip *IPConfig, allowRegex bool) {
	// 获取方式对外统一为 netInterface / url，兼容大小写输入。
	switch strings.ToLower(strings.TrimSpace(ip.GetType)) {
	case "netinterface":
		ip.GetType = "netInterface"
	case "url":
		ip.GetType = "url"
	default:
		ip.GetType = strings.TrimSpace(ip.GetType)
	}
	ip.NetInterface = strings.TrimSpace(ip.NetInterface)
	ip.IPv6Reg = strings.TrimSpace(ip.IPv6Reg)
	if !allowRegex {
		ip.IPv6Reg = ""
	}
	urls := make([]string, 0, len(ip.URLs))
	for _, raw := range ip.URLs {
		u := strings.TrimSpace(raw)
		if u != "" {
			urls = append(urls, u)
		}
	}
	ip.URLs = urls
	domains := make([]string, 0, len(ip.Domains))
	for _, raw := range ip.Domains {
		d := strings.ToLower(strings.TrimSpace(raw))
		if d != "" {
			domains = append(domains, d)
		}
	}
	ip.Domains = domains
}

// ValidateConfig 校验配置合法性；直接调用时不会修改入参，保存前由调用方规范化。
func ValidateConfig(cfg Config) error {
	normalizeConfig(&cfg)
	if cfg.IntervalSeconds < 1 || cfg.IntervalSeconds > 65535 {
		return fmt.Errorf("同步间隔必须在 1-65535 秒之间（当前 %d）", cfg.IntervalSeconds)
	}
	if len(cfg.Providers) > maxProviders {
		return fmt.Errorf("服务商配置最多 %d 条（当前 %d 条）", maxProviders, len(cfg.Providers))
	}
	seenIDs := make(map[string]struct{}, len(cfg.Providers))
	for i, p := range cfg.Providers {
		prefix := fmt.Sprintf("第 %d 条服务商配置", i+1)
		if p.ID == "" {
			return fmt.Errorf("%s缺少 ID", prefix)
		}
		if len(p.ID) > 64 {
			return fmt.Errorf("%s ID 过长（最多 64 字符）", prefix)
		}
		if _, ok := seenIDs[p.ID]; ok {
			return fmt.Errorf("%s ID 重复: %s", prefix, p.ID)
		}
		seenIDs[p.ID] = struct{}{}
		if _, ok := supportedProviders[p.Provider]; !ok {
			return fmt.Errorf("%s服务商类型不支持: %q", prefix, p.Provider)
		}
		if err := validateCredentials(p); err != nil {
			return fmt.Errorf("%s%w", prefix, err)
		}
		if p.TTL < 0 || p.TTL > maxTTL {
			return fmt.Errorf("%s TTL 必须在 0-86400 秒之间（当前 %d）", prefix, p.TTL)
		}
		if !p.IPv4.Enable && !p.IPv6.Enable {
			return fmt.Errorf("%s至少启用 IPv4 或 IPv6 之一", prefix)
		}
		if err := validateIPConfig("IPv4", p.IPv4, false); err != nil {
			return fmt.Errorf("%s%w", prefix, err)
		}
		if err := validateIPConfig("IPv6", p.IPv6, true); err != nil {
			return fmt.Errorf("%s%w", prefix, err)
		}
	}
	return nil
}

// validateCredentials 校验指定服务商的凭据完整性。
func validateCredentials(p ProviderConfig) error {
	switch p.Provider {
	case "alidns", "tencentcloud", "huaweicloud":
		if p.AccessKeyID == "" {
			return errors.New("缺少 Access Key ID / SecretId")
		}
		if p.AccessKeySecret == "" {
			return errors.New("缺少 Access Key Secret")
		}
	case "cloudflare":
		if p.AccessKeySecret == "" {
			return errors.New("缺少 Cloudflare API Token")
		}
	}
	return nil
}

// validateIPConfig 校验单个协议族配置；allowRegex 表示该协议族是否允许配置 IPv6 正则。
func validateIPConfig(name string, ip IPConfig, allowRegex bool) error {
	if !ip.Enable {
		return nil
	}
	switch ip.GetType {
	case "netInterface":
		// 网卡名可以为空，表示自动选择全部已启用非回环网卡。
	case "url":
		if len(ip.URLs) == 0 {
			return fmt.Errorf("%s 启用 URL 获取方式时至少填写一个 URL", name)
		}
		for _, raw := range ip.URLs {
			u, err := url.Parse(raw)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return fmt.Errorf("%s URL 不合法: %q（必须以 http:// 或 https:// 开头）", name, raw)
			}
		}
	default:
		return fmt.Errorf("%s 获取方式不合法: %q（仅支持 netInterface 或 url）", name, ip.GetType)
	}
	if len(ip.Domains) == 0 {
		return fmt.Errorf("%s 启用时至少填写一个域名", name)
	}
	for _, domain := range ip.Domains {
		if len(domain) > 253 || !domainPattern.MatchString(domain) {
			return fmt.Errorf("%s 域名不合法: %q", name, domain)
		}
	}
	if allowRegex && ip.IPv6Reg != "" {
		if _, err := regexp.Compile(ip.IPv6Reg); err != nil {
			return fmt.Errorf("%s IPv6 匹配正则不合法: %v", name, err)
		}
	}
	return nil
}

// MaskSecrets 返回配置副本，将非空 AccessKeySecret 替换为固定掩码。
func MaskSecrets(cfg Config) Config {
	out := cfg
	out.Providers = make([]ProviderConfig, len(cfg.Providers))
	for i, p := range cfg.Providers {
		if p.AccessKeySecret != "" {
			p.AccessKeySecret = secretMask
		}
		out.Providers[i] = p
	}
	return out
}

// MergeSecrets 按服务商 ID 合并页面提交配置与旧配置：提交值为空或等于掩码时沿用旧密钥。
func MergeSecrets(req Config, old Config) Config {
	oldByID := make(map[string]ProviderConfig, len(old.Providers))
	for _, p := range old.Providers {
		oldByID[p.ID] = p
	}
	out := req
	out.Providers = make([]ProviderConfig, len(req.Providers))
	for i, p := range req.Providers {
		if oldP, ok := oldByID[p.ID]; ok {
			if p.AccessKeySecret == "" || p.AccessKeySecret == secretMask {
				p.AccessKeySecret = oldP.AccessKeySecret
			}
		}
		out.Providers[i] = p
	}
	return out
}

// GenerateProviderID 使用 crypto/rand 生成 16 位十六进制服务商配置 ID。
func GenerateProviderID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("生成服务商 ID 失败: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}
