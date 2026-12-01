// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"fmt"
	"math/rand/v2"

	"mtun/pkg/proto"
)

// 自动分配端口的默认范围：客户端或服务端添加规则时公网端口留空（Listen==0），
// 由服务端在此范围内随机选取空闲端口分配并回填。
// 管理员可通过 publish.port_range 调整该段；显式指定的端口不受它限制。
const (
	autoPortMin = 10010
	autoPortMax = 20000
)

// autoRange 返回自动分配端口段：配置了 publish.port_range 则使用配置值，
// 否则使用默认 10010-20000。
func (m *Manager) autoRange() (int, int) {
	if m.portRange[0] > 0 {
		return m.portRange[0], m.portRange[1]
	}
	return autoPortMin, autoPortMax
}

// SetReservedPorts 登记服务端本地发布规则（cfg.publish.rules）占用的端口，
// 自动分配时避开它们——这些监听不属于任何客户端节点，对 Manager 不可见。
func (m *Manager) SetReservedPorts(ports []int) {
	reserved := make(map[int]struct{}, len(ports))
	for _, p := range ports {
		if p > 0 {
			reserved[p] = struct{}{}
		}
	}
	m.mu.Lock()
	m.reservedPorts = reserved
	m.mu.Unlock()
}

// allocatePortsLocked 为 specs 中 Listen==0 的规则在自动分配段内分配未被占用的端口，
// 原地写回 specs。调用方必须持有 Manager.mu。
// 返回是否发生过分配（用于决定是否向客户端回补 RulesSync）。
//
// 自动分配段默认 10010-20000，可由 publish.port_range 调整；仍做冲突检测：
// 已被任意节点规则占用、服务端本地发布规则占用，以及本批中已显式指定 /
// 已分配的端口都不会被选中。显式端口（Listen>0）原样保留，不受范围限制。
func (m *Manager) allocatePortsLocked(specs []proto.PublishRule) (bool, error) {
	lo, hi := m.autoRange()
	used := make(map[int]struct{}, len(m.reservedPorts)+len(specs))
	for p := range m.reservedPorts {
		used[p] = struct{}{}
	}
	for _, n := range m.nodes {
		for _, s := range n.specs {
			if s.Listen > 0 {
				used[s.Listen] = struct{}{}
			}
		}
		for _, r := range n.rules {
			if r.spec.Listen > 0 {
				used[r.spec.Listen] = struct{}{}
			}
		}
	}
	for _, s := range specs {
		if s.Listen > 0 {
			used[s.Listen] = struct{}{}
		}
	}

	allocated := false
	for i := range specs {
		if specs[i].Listen != 0 {
			continue
		}
		p, err := pickAutoPort(used, lo, hi)
		if err != nil {
			return allocated, err
		}
		specs[i].Listen = p
		used[p] = struct{}{}
		allocated = true
	}
	return allocated, nil
}

// pickAutoPort 在 [lo, hi] 中随机选一个不在 used 中的端口。
func pickAutoPort(used map[int]struct{}, lo, hi int) (int, error) {
	total := hi - lo + 1
	start := lo + rand.IntN(total)
	for i := 0; i < total; i++ {
		p := lo + (start-lo+i)%total
		if _, hit := used[p]; !hit {
			return p, nil
		}
	}
	return 0, fmt.Errorf("自动分配端口段 %d-%d 已用尽", lo, hi)
}

// HasAutoPort 判断规则列表中是否存在待自动分配的端口（Listen==0）。
func HasAutoPort(specs []proto.PublishRule) bool {
	for _, s := range specs {
		if s.Listen == 0 {
			return true
		}
	}
	return false
}
