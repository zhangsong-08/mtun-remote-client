// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

// Package meshpolicy 持久化每个节点的组网访问策略：允许哪些节点、
// 通过哪些网段与端口访问本节点，以及是否允许访问其背后的局域网。
package meshpolicy

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strings"
	"sync"

	"mtun/pkg/proto"
)

const formatVersion = 1

type file struct {
	Version int                         `json:"version"`
	Nodes   map[string]proto.MeshPolicy `json:"nodes"`
}

// Store 是节点到组网策略的映射，落盘到 <服务端配置>.mesh.json。
type Store struct {
	mu    sync.RWMutex
	path  string
	nodes map[string]proto.MeshPolicy
}

// Load 读取策略文件；文件不存在时返回空存储，内容损坏时返回错误。
func Load(path string) (*Store, error) {
	s := &Store{path: path, nodes: map[string]proto.MeshPolicy{}}
	if path == "" {
		return s, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, err
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("组网策略格式错误: %w", err)
	}
	for id, p := range f.Nodes {
		if normalized, err := Normalize(p); err == nil {
			s.nodes[id] = normalized
		}
	}
	return s, nil
}

// Get 返回节点策略；不存在时返回零值（不限制来源节点、只允许本机虚拟 IP）。
func (s *Store) Get(nodeID string) proto.MeshPolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return clone(s.nodes[nodeID])
}

// All 返回全部策略的副本。
func (s *Store) All() map[string]proto.MeshPolicy {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]proto.MeshPolicy, len(s.nodes))
	for id, p := range s.nodes {
		out[id] = clone(p)
	}
	return out
}

// Set 归一化并保存节点策略，写盘失败时回滚内存。
func (s *Store) Set(nodeID string, p proto.MeshPolicy) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return errors.New("缺少节点 ID")
	}
	normalized, err := Normalize(p)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, had := s.nodes[nodeID]
	s.nodes[nodeID] = normalized
	if err := s.saveLocked(); err != nil {
		if had {
			s.nodes[nodeID] = prev
		} else {
			delete(s.nodes, nodeID)
		}
		return err
	}
	return nil
}

// SetAllowLAN 只更新「允许访问局域网」开关，保留管理员设置的其他字段。
func (s *Store) SetAllowLAN(nodeID string, allow bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.nodes[nodeID]
	if p.AllowLAN == allow {
		return nil
	}
	p.AllowLAN = allow
	s.nodes[nodeID] = p
	if err := s.saveLocked(); err != nil {
		p.AllowLAN = !allow
		s.nodes[nodeID] = p
		return err
	}
	return nil
}

// Remove 删除节点策略（节点不再需要限制时使用）。
func (s *Store) Remove(nodeID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, had := s.nodes[nodeID]
	if !had {
		return nil
	}
	delete(s.nodes, nodeID)
	if err := s.saveLocked(); err != nil {
		s.nodes[nodeID] = prev
		return err
	}
	return nil
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	data, err := json.MarshalIndent(file{Version: formatVersion, Nodes: s.nodes}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, append(data, '\n'), 0o600)
}

// Normalize 清理空白、校验网段与端口区间，并排序去重。
func Normalize(p proto.MeshPolicy) (proto.MeshPolicy, error) {
	out := proto.MeshPolicy{
		AllowNodes: cleanList(p.AllowNodes),
		AllowLAN:   p.AllowLAN,
	}
	cidrs, err := cleanCIDRs(p.AllowCIDRs)
	if err != nil {
		return out, fmt.Errorf("允许访问的网段: %w", err)
	}
	out.AllowCIDRs = cidrs
	subnets, err := cleanCIDRs(p.Subnets)
	if err != nil {
		return out, fmt.Errorf("声明的内网网段: %w", err)
	}
	out.Subnets = subnets
	ports, err := cleanPorts(p.AllowPorts)
	if err != nil {
		return out, err
	}
	out.AllowPorts = ports
	return out, nil
}

func cleanList(in []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func cleanCIDRs(in []string) ([]string, error) {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		_, ipnet, err := net.ParseCIDR(v)
		if err != nil {
			return nil, fmt.Errorf("%q 不是合法网段", v)
		}
		c := ipnet.String()
		if _, dup := seen[c]; dup {
			continue
		}
		seen[c] = struct{}{}
		out = append(out, c)
	}
	sort.Strings(out)
	return out, nil
}

func cleanPorts(in []proto.PortRange) ([]proto.PortRange, error) {
	seen := map[proto.PortRange]struct{}{}
	out := make([]proto.PortRange, 0, len(in))
	for _, r := range in {
		if r.From == 0 && r.To == 0 {
			continue
		}
		if r.To == 0 {
			r.To = r.From
		}
		if r.From < 1 || r.From > 65535 || r.To < 1 || r.To > 65535 {
			return nil, fmt.Errorf("端口需在 1-65535 之间")
		}
		if r.From > r.To {
			r.From, r.To = r.To, r.From
		}
		if _, dup := seen[r]; dup {
			continue
		}
		seen[r] = struct{}{}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].From != out[j].From {
			return out[i].From < out[j].From
		}
		return out[i].To < out[j].To
	})
	return out, nil
}

func clone(p proto.MeshPolicy) proto.MeshPolicy {
	cp := p
	cp.AllowNodes = append([]string(nil), p.AllowNodes...)
	cp.AllowCIDRs = append([]string(nil), p.AllowCIDRs...)
	cp.Subnets = append([]string(nil), p.Subnets...)
	cp.AllowPorts = append([]proto.PortRange(nil), p.AllowPorts...)
	return cp
}
