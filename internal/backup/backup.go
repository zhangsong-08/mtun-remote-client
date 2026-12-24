// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

// Package backup 导出与恢复 mtun 的运行配置及同目录状态文件。
//
// 备份文件是一个 JSON 信封（不是 zip），内容为「文件名 -> base64 文件内容」，
// 不含路径信息，恢复时只允许写回 <配置路径> 及其已知后缀的附属文件。
package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"mtun/internal/config"
)

const (
	// FormatVersion 是备份格式版本；升级格式时递增。
	FormatVersion = 1
	// MaxFileSize 是单个文件大小上限，避免误把超大文件打包进备份。
	MaxFileSize = 8 << 20
)

// sidecarSuffixes 列出随主配置一起备份的附属文件后缀（文件名为 <配置路径><后缀>）。
// 前五项与 Web 登录、面板 PIN、本机 API 凭据相关，后四项是节点/规则/流量状态。
var sidecarSuffixes = []string{
	"",
	".join",
	".joinplain",
	".passwd",
	".pin",
	".apitoken",
	".access.json",
	".rules.json",
	".nodepass.json",
	".traffic.json",
	// 组网密钥：丢失后其他节点无法解密本机流量，必须随配置一起备份。
	".netkey",
}

// Archive 是备份文件的 JSON 信封。
// Files 的键是文件名（不含目录），值在 JSON 中以 base64 编码。
type Archive struct {
	Version   int               `json:"version"`
	Role      string            `json:"role"`
	CreatedAt time.Time         `json:"created_at"`
	Host      string            `json:"host,omitempty"`
	Files     map[string][]byte `json:"files"`
}

// FileCount 返回备份包含的文件数量。
func (a *Archive) FileCount() int {
	return len(a.Files)
}

// Names 返回按字典序排序的文件名列表。
func (a *Archive) Names() []string {
	out := make([]string, 0, len(a.Files))
	for name := range a.Files {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Export 读取配置目录下存在的文件并打包。role 写入备份头部，恢复时校验。
func Export(cfgPath string, role config.Role) (*Archive, error) {
	cfgPath = strings.TrimSpace(cfgPath)
	if cfgPath == "" {
		return nil, errors.New("缺少配置文件路径")
	}
	base := filepath.Base(cfgPath)
	ar := &Archive{
		Version:   FormatVersion,
		Role:      string(role),
		CreatedAt: time.Now(),
		Files:     map[string][]byte{},
	}
	if host, err := os.Hostname(); err == nil {
		ar.Host = host
	}
	for _, suffix := range sidecarSuffixes {
		path := cfgPath + suffix
		info, err := os.Stat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("读取 %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > MaxFileSize {
			return nil, fmt.Errorf("文件 %s 超过 %d MB，无法打包", path, MaxFileSize>>20)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("读取 %s: %w", path, err)
		}
		ar.Files[base+suffix] = data
	}
	if len(ar.Files) == 0 {
		return nil, fmt.Errorf("在 %s 附近没有找到可备份的文件", cfgPath)
	}
	return ar, nil
}

// Encode 把备份序列化成可写盘的 JSON 文本。
func Encode(a *Archive) ([]byte, error) {
	data, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("生成备份内容: %w", err)
	}
	return append(data, '\n'), nil
}

// Decode 解析备份文件内容并做基础校验。
func Decode(data []byte) (*Archive, error) {
	var ar Archive
	if err := json.Unmarshal(data, &ar); err != nil {
		return nil, fmt.Errorf("备份文件格式错误: %w", err)
	}
	if ar.Version != FormatVersion {
		return nil, fmt.Errorf("备份格式版本 %d 不受支持（当前支持 %d）", ar.Version, FormatVersion)
	}
	if len(ar.Files) == 0 {
		return nil, errors.New("备份文件不包含任何文件")
	}
	return &ar, nil
}

// Restore 把备份写回配置目录。role 必须与备份记录的角色一致。
// 先写临时文件再统一 rename，任一步失败都不会留下半写的目标文件。
func Restore(cfgPath string, role config.Role, ar *Archive) ([]string, error) {
	cfgPath = strings.TrimSpace(cfgPath)
	if cfgPath == "" {
		return nil, errors.New("缺少配置文件路径")
	}
	if ar == nil || len(ar.Files) == 0 {
		return nil, errors.New("备份内容为空")
	}
	if ar.Role != string(role) {
		return nil, fmt.Errorf("备份来自 %q 角色，当前为 %q，请使用对应角色恢复", ar.Role, role)
	}
	base := filepath.Base(cfgPath)
	dir := filepath.Dir(cfgPath)

	// 只允许写回主配置及其已知后缀，阻止路径穿越与任意文件覆盖。
	allowed := make(map[string]struct{}, len(sidecarSuffixes))
	for _, suffix := range sidecarSuffixes {
		allowed[base+suffix] = struct{}{}
	}
	names := ar.Names()
	for _, name := range names {
		if _, ok := allowed[name]; !ok {
			return nil, fmt.Errorf("备份包含不受支持的文件 %q", name)
		}
	}
	if _, ok := ar.Files[base]; !ok {
		return nil, fmt.Errorf("备份缺少主配置文件 %q", base)
	}

	type staged struct {
		target string
		temp   string
	}
	temps := make([]staged, 0, len(names))
	cleanup := func() {
		for _, s := range temps {
			_ = os.Remove(s.temp)
		}
	}
	for _, name := range names {
		data := ar.Files[name]
		if len(data) > MaxFileSize {
			cleanup()
			return nil, fmt.Errorf("备份中的 %s 超过 %d MB，拒绝恢复", name, MaxFileSize>>20)
		}
		target := filepath.Join(dir, name)
		temp := target + ".restore.tmp"
		if err := os.WriteFile(temp, data, 0o600); err != nil {
			cleanup()
			return nil, fmt.Errorf("写入 %s: %w", temp, err)
		}
		temps = append(temps, staged{target: target, temp: temp})
	}
	for i, s := range temps {
		if err := os.Rename(s.temp, s.target); err != nil {
			for _, rest := range temps[i:] {
				_ = os.Remove(rest.temp)
			}
			return nil, fmt.Errorf("替换 %s: %w", s.target, err)
		}
	}
	return names, nil
}

// ConfigRole 读取配置文件中的 role 字段，用于恢复时确定目标角色。
func ConfigRole(cfgPath string) (config.Role, error) {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return "", err
	}
	var partial struct {
		Role config.Role `yaml:"role"`
	}
	if err := yaml.Unmarshal(data, &partial); err != nil {
		return "", fmt.Errorf("解析配置文件角色: %w", err)
	}
	if partial.Role != config.RoleServer && partial.Role != config.RoleClient {
		return "", fmt.Errorf("配置文件角色 %q 无法识别", partial.Role)
	}
	return partial.Role, nil
}
