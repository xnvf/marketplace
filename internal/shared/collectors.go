package shared

import (
	"fmt"
	"strings"
)

type CollectorParamSpec struct {
	Key          string `json:"key"`
	Label        string `json:"label"`
	InputType    string `json:"input_type"`
	Required     bool   `json:"required"`
	DefaultValue string `json:"default_value"`
	Placeholder  string `json:"placeholder"`
	Description  string `json:"description"`
}

type CollectorCatalogItem struct {
	ID             string               `json:"id"`
	Name           string               `json:"name"`
	Kind           CollectorKind        `json:"kind"`
	Category       string               `json:"category"`
	Description    string               `json:"description"`
	DefaultEnabled bool                 `json:"default_enabled"`
	AllowMultiple  bool                 `json:"allow_multiple"`
	Params         []CollectorParamSpec `json:"params"`
}

func CollectorCatalog() []CollectorCatalogItem {
	return []CollectorCatalogItem{
		{
			ID:             "cpu",
			Name:           "CPU 使用率",
			Kind:           CollectorCPUUsage,
			Category:       "builtin",
			Description:    "采集整机 CPU 总使用率与分核心使用率。",
			DefaultEnabled: true,
		},
		{
			ID:             "memory",
			Name:           "内存使用率",
			Kind:           CollectorMemory,
			Category:       "builtin",
			Description:    "采集内存总量、已用量和使用率。",
			DefaultEnabled: true,
		},
		{
			ID:             "gpu-nvidia",
			Name:           "NVIDIA GPU",
			Kind:           CollectorNvidiaGPU,
			Category:       "builtin",
			Description:    "采集 GPU 核心利用率、显存使用和功耗相关信息。",
			DefaultEnabled: true,
		},
		{
			ID:             "power",
			Name:           "整机功耗",
			Kind:           CollectorRAPLPower,
			Category:       "builtin",
			Description:    "优先通过 Linux RAPL 接口采集功耗，接口不存在时自动跳过。",
			DefaultEnabled: true,
		},
		{
			ID:            "command",
			Name:          "命令采集器",
			Kind:          CollectorCommand,
			Category:      "extension",
			Description:   "执行白名单命令并解析输出，适合补充非内置指标。",
			AllowMultiple: true,
			Params: []CollectorParamSpec{
				{
					Key:         "command",
					Label:       "命令",
					InputType:   "text",
					Required:    true,
					Placeholder: "例如：/usr/local/bin/gpu-extra-metrics",
					Description: "采集时执行的命令。",
				},
				{
					Key:          "timeout_seconds",
					Label:        "超时秒数",
					InputType:    "number",
					Required:     false,
					DefaultValue: "10",
					Description:  "单次命令执行超时。",
				},
			},
		},
	}
}

func DefaultCollectorProfile(profileID, profileName, description string, intervalSeconds int) CollectorProfile {
	if strings.TrimSpace(profileID) == "" {
		profileID = "default-linux"
	}
	if strings.TrimSpace(profileName) == "" {
		profileName = profileID
	}
	if strings.TrimSpace(description) == "" {
		description = "Default Linux pull profile"
	}
	if intervalSeconds <= 0 {
		intervalSeconds = 15
	}
	profile := CollectorProfile{
		ID:              profileID,
		Name:            profileName,
		Description:     description,
		IntervalSeconds: intervalSeconds,
		Enabled:         true,
		Collectors:      []CollectorSpec{},
	}
	for _, item := range CollectorCatalog() {
		if !item.DefaultEnabled {
			continue
		}
		profile.Collectors = append(profile.Collectors, CollectorSpec{
			ID:      item.ID,
			Name:    item.Name,
			Kind:    item.Kind,
			Enabled: true,
			Params:  defaultCollectorParams(item),
		})
	}
	return profile
}

func NormalizeCollectorProfile(profile CollectorProfile, fallbackDescription string) CollectorProfile {
	catalog := catalogByKind()
	profile.ID = strings.TrimSpace(profile.ID)
	if profile.ID == "" {
		profile.ID = "default-linux"
	}
	profile.Name = strings.TrimSpace(profile.Name)
	if profile.Name == "" {
		profile.Name = profile.ID
	}
	if strings.TrimSpace(profile.Description) == "" {
		profile.Description = fallbackDescription
	}
	if strings.TrimSpace(profile.Description) == "" {
		profile.Description = "Runtime collector profile"
	}
	if profile.IntervalSeconds <= 0 {
		profile.IntervalSeconds = 15
	}
	profile.Enabled = true
	if profile.Collectors == nil {
		profile.Collectors = []CollectorSpec{}
	}
	normalized := make([]CollectorSpec, 0, len(profile.Collectors))
	for i, collector := range profile.Collectors {
		if strings.TrimSpace(collector.ID) == "" {
			collector.ID = fmt.Sprintf("collector-%d", i+1)
		}
		if item, ok := catalog[collector.Kind]; ok {
			if strings.TrimSpace(collector.Name) == "" {
				collector.Name = item.Name
			}
			collector.Params = mergeCollectorParams(defaultCollectorParams(item), collector.Params)
		} else if collector.Params == nil {
			collector.Params = map[string]string{}
		}
		if strings.TrimSpace(collector.Name) == "" {
			collector.Name = string(collector.Kind)
		}
		collector.Enabled = collector.Enabled || collector.Kind != ""
		normalized = append(normalized, collector)
	}
	profile.Collectors = normalized
	return profile
}

func catalogByKind() map[CollectorKind]CollectorCatalogItem {
	out := make(map[CollectorKind]CollectorCatalogItem, len(CollectorCatalog()))
	for _, item := range CollectorCatalog() {
		out[item.Kind] = item
	}
	return out
}

func defaultCollectorParams(item CollectorCatalogItem) map[string]string {
	if len(item.Params) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(item.Params))
	for _, param := range item.Params {
		if strings.TrimSpace(param.DefaultValue) != "" {
			out[param.Key] = param.DefaultValue
		}
	}
	return out
}

func mergeCollectorParams(defaults, values map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range defaults {
		out[key] = value
	}
	for key, value := range values {
		if strings.TrimSpace(key) == "" {
			continue
		}
		out[key] = value
	}
	return out
}
