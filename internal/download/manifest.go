package download

import (
	"encoding/json"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/tagflow/music-tag/internal/model"
)

const ProviderProtocolV1 = "tagflow-provider-v1"

var (
	providerIDRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,63}$`)
	providerVerRe    = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,63}$`)
	providerKeyRe    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	providerSHA256Re = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
)

type ProviderConfigOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

type ProviderConfigField struct {
	Key         string                 `json:"key"`
	Label       string                 `json:"label"`
	Type        string                 `json:"type"` // text | url | password | number | boolean | select
	Required    bool                   `json:"required,omitempty"`
	Secret      bool                   `json:"secret,omitempty"`
	EnvAllowed  bool                   `json:"env_allowed,omitempty"`
	Default     string                 `json:"default,omitempty"`
	Placeholder string                 `json:"placeholder,omitempty"`
	Help        string                 `json:"help,omitempty"`
	Options     []ProviderConfigOption `json:"options,omitempty"`
}

type ProviderExecutable struct {
	Path   string   `json:"path"`
	SHA256 string   `json:"sha256"`
	Args   []string `json:"args,omitempty"`
}

type ProviderManifest struct {
	ManifestVersion int                           `json:"manifest_version"`
	ID              string                        `json:"id"`
	Name            string                        `json:"name"`
	Version         string                        `json:"version"`
	Protocol        string                        `json:"protocol"`
	Description     string                        `json:"description,omitempty"`
	Capabilities    []string                      `json:"capabilities"`
	Sources         []SourceOption                `json:"sources"`
	Qualities       []QualityOption               `json:"qualities"`
	DefaultQuality  string                        `json:"default_quality"`
	RateRules       []RateRule                    `json:"rate_rules,omitempty"`
	ConfigFields    []ProviderConfigField         `json:"config_fields,omitempty"`
	Executables     map[string]ProviderExecutable `json:"executables"`
}

type InstalledProvider struct {
	Manifest          ProviderManifest `json:"manifest"`
	InstalledAt       time.Time        `json:"installed_at"`
	PlatformSupported bool             `json:"platform_supported"`
	CurrentPlatform   string           `json:"current_platform"`
}

func currentPlatformKey() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}

func validateManifest(m ProviderManifest) error {
	if m.ManifestVersion != 1 {
		return fmt.Errorf("不支持的 Provider 清单版本")
	}
	if m.Protocol != ProviderProtocolV1 {
		return fmt.Errorf("不支持的 Provider 协议: %s", m.Protocol)
	}
	if !providerIDRe.MatchString(m.ID) {
		return fmt.Errorf("Provider ID 不合法")
	}
	if !providerVerRe.MatchString(m.Version) {
		return fmt.Errorf("Provider 版本号不合法")
	}
	if strings.TrimSpace(m.Name) == "" {
		return fmt.Errorf("Provider 名称不能为空")
	}
	caps := make(map[string]bool)
	for _, c := range m.Capabilities {
		switch c {
		case "search", "download", "lyrics", "artwork", "test":
			caps[c] = true
		default:
			return fmt.Errorf("未知能力: %s", c)
		}
	}
	if !caps["search"] || !caps["download"] {
		return fmt.Errorf("Provider 至少需要声明 search 和 download 能力")
	}
	if len(m.Sources) == 0 {
		return fmt.Errorf("Provider 至少需要一个音乐源")
	}
	seenSources := make(map[string]bool)
	for _, s := range m.Sources {
		if !providerKeyRe.MatchString(s.Key) || strings.TrimSpace(s.Name) == "" {
			return fmt.Errorf("音乐源声明不合法")
		}
		if seenSources[s.Key] {
			return fmt.Errorf("音乐源重复: %s", s.Key)
		}
		seenSources[s.Key] = true
	}
	if len(m.Qualities) == 0 {
		return fmt.Errorf("Provider 至少需要一个音质选项")
	}
	seenQ := make(map[string]bool)
	for _, q := range m.Qualities {
		if strings.TrimSpace(q.ID) == "" || strings.TrimSpace(q.Label) == "" {
			return fmt.Errorf("音质声明不合法")
		}
		if seenQ[q.ID] {
			return fmt.Errorf("音质 ID 重复: %s", q.ID)
		}
		seenQ[q.ID] = true
	}
	if m.DefaultQuality == "" {
		m.DefaultQuality = m.Qualities[0].ID
	}
	if !seenQ[m.DefaultQuality] {
		return fmt.Errorf("默认音质不在音质列表中")
	}
	seenFields := make(map[string]bool)
	for _, f := range m.ConfigFields {
		if !providerKeyRe.MatchString(f.Key) {
			return fmt.Errorf("配置字段 key 不合法: %s", f.Key)
		}
		if seenFields[f.Key] {
			return fmt.Errorf("配置字段重复: %s", f.Key)
		}
		seenFields[f.Key] = true
		if strings.TrimSpace(f.Label) == "" {
			return fmt.Errorf("配置字段 %s 缺少名称", f.Key)
		}
		switch f.Type {
		case "text", "url", "password", "number", "boolean", "select":
		default:
			return fmt.Errorf("配置字段 %s 类型不支持: %s", f.Key, f.Type)
		}
		if f.Type == "select" && len(f.Options) == 0 {
			return fmt.Errorf("下拉配置字段 %s 缺少选项", f.Key)
		}
	}
	if len(m.Executables) == 0 {
		return fmt.Errorf("Provider 清单缺少可执行文件声明")
	}
	for platform, exe := range m.Executables {
		if strings.TrimSpace(platform) == "" || strings.TrimSpace(exe.Path) == "" {
			return fmt.Errorf("平台可执行文件声明不合法")
		}
		if !providerSHA256Re.MatchString(exe.SHA256) {
			return fmt.Errorf("平台 %s 的可执行文件缺少有效 SHA-256", platform)
		}
	}
	return nil
}

func (m ProviderManifest) hasCapability(cap string) bool {
	for _, c := range m.Capabilities {
		if c == cap {
			return true
		}
	}
	return false
}

func (m ProviderManifest) supportsCurrentPlatform() bool {
	_, ok := m.Executables[currentPlatformKey()]
	return ok
}

func (m ProviderManifest) descriptorFor(instance model.ProviderInstance) ProviderDescriptor {
	desc := ProviderDescriptor{
		ID:             instance.ID,
		Name:           instance.Name,
		Version:        m.Version,
		DefaultQuality: m.DefaultQuality,
		Sources:        append([]SourceOption(nil), m.Sources...),
		Qualities:      append([]QualityOption(nil), m.Qualities...),
		RateRules:      append([]RateRule(nil), m.RateRules...),
		Capabilities:   append([]string(nil), m.Capabilities...),
	}
	return desc
}

func manifestFromJSON(b []byte) (ProviderManifest, error) {
	var m ProviderManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return m, err
	}
	if m.DefaultQuality == "" && len(m.Qualities) > 0 {
		m.DefaultQuality = m.Qualities[0].ID
	}
	if err := validateManifest(m); err != nil {
		return m, err
	}
	return m, nil
}
