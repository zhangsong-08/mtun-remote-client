// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import "time"

const (
	// historyInterval 是流量趋势的采样周期。
	historyInterval = 60 * time.Second
	// historyPoints 是每个节点保留的采样点数（60s * 1440 = 近 24 小时）。
	historyPoints = 1440
)

// UsagePoint 是趋势图上的一个采样点：该分钟新增流量（MB）。
type UsagePoint struct {
	At int64   `json:"at"` // 采样时刻，Unix 秒
	MB float64 `json:"mb"`
}

// usageHistory 是单个节点（或全部节点汇总）的环形采样缓冲，保存累计总字节。
type usageHistory struct {
	at    [historyPoints]int64
	total [historyPoints]int64
	head  int // 下一次写入位置
	size  int
}

func (h *usageHistory) push(at, total int64) {
	h.at[h.head] = at
	h.total[h.head] = total
	h.head = (h.head + 1) % historyPoints
	if h.size < historyPoints {
		h.size++
	}
}

// points 把累计值转换为逐分钟增量序列（最旧 → 最新）。首点增量为 0。
func (h *usageHistory) points() []UsagePoint {
	out := make([]UsagePoint, 0, h.size)
	for i := 0; i < h.size; i++ {
		idx := (h.head - h.size + i + historyPoints) % historyPoints
		prev := h.total[idx]
		if i > 0 {
			prev = h.total[(idx-1+historyPoints)%historyPoints]
		}
		delta := h.total[idx] - prev
		if delta < 0 {
			delta = 0 // 统计被重置（如持久化文件重建）时不显示负增长
		}
		out = append(out, UsagePoint{At: h.at[idx], MB: float64(delta) / (1024 * 1024)})
	}
	return out
}

// sampleUsageHistory 记录当前所有节点累计总量的一个采样点。
// 汇总序列使用空节点 ID 作为 key，node="" 即可读取全部节点合计。
func (m *Manager) sampleUsageHistory() {
	now := m.now().Unix()
	totals := map[string]int64{"": 0}
	for _, u := range m.AllUsage() {
		totals[u.NodeID] = u.TotalBytes
		totals[""] += u.TotalBytes
	}
	m.historyMu.Lock()
	defer m.historyMu.Unlock()
	if m.history == nil {
		m.history = map[string]*usageHistory{}
	}
	for id, total := range totals {
		h := m.history[id]
		if h == nil {
			h = &usageHistory{}
			m.history[id] = h
		}
		h.push(now, total)
	}
}

// UsageHistory 返回节点（node == "" 时为全部节点汇总）的每分钟增量序列。
func (m *Manager) UsageHistory(node string) []UsagePoint {
	m.historyMu.Lock()
	h := m.history[node]
	var points []UsagePoint
	if h != nil {
		points = h.points()
	}
	m.historyMu.Unlock()
	if points == nil {
		points = []UsagePoint{}
	}
	return points
}

func (m *Manager) historyLoop(stop chan struct{}) {
	ticker := time.NewTicker(historyInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			m.sampleUsageHistory()
		case <-stop:
			return
		}
	}
}
