// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"encoding/json"
	"os"
	"time"
)

// trafficSaveInterval 是用量统计落盘的周期；Close 时还会再做一次最终落盘。
const trafficSaveInterval = 30 * time.Second

type trafficFile struct {
	Version int                     `json:"version"`
	Nodes   map[string]trafficEntry `json:"nodes"`
}

// SetTrafficPath 设置用量持久化文件路径，加载已有数据并启动后台定时落盘。
// 传空路径表示不持久化（测试默认）。重复调用会先停掉旧循环。
func (m *Manager) SetTrafficPath(path string) error {
	m.trafficMu.Lock()
	if m.trafficStop != nil {
		close(m.trafficStop)
		m.trafficStop = nil
	}
	m.trafficPath = path
	stop := make(chan struct{})
	m.trafficStop = stop
	m.trafficMu.Unlock()

	if path != "" {
		if err := m.loadTraffic(); err != nil {
			return err
		}
		go m.trafficLoop(stop)
	}
	return nil
}

// SaveTraffic 把当前所有节点用量原子写入持久化文件。未配置路径时为 no-op。
func (m *Manager) SaveTraffic() error {
	m.trafficMu.Lock()
	path := m.trafficPath
	m.trafficMu.Unlock()
	if path == "" {
		return nil
	}
	f := trafficFile{Version: 1, Nodes: map[string]trafficEntry{}}
	for _, s := range m.AllUsage() {
		f.Nodes[s.NodeID] = trafficEntry{
			DayStart:     s.DayStart.Unix(),
			WeekStart:    s.WeekStart.Unix(),
			MonthStart:   s.MonthStart.Unix(),
			DayBytes:     s.DayBytes,
			WeeklyBytes:  s.WeeklyBytes,
			MonthlyBytes: s.MonthlyBytes,
			TotalBytes:   s.TotalBytes,
		}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(path, data)
}

// AllUsage 返回所有有记录的节点用量快照。
func (m *Manager) AllUsage() []UsageSnapshot {
	m.usageMu.Lock()
	ids := make([]string, 0, len(m.usage))
	for id := range m.usage {
		ids = append(ids, id)
	}
	m.usageMu.Unlock()
	out := make([]UsageSnapshot, 0, len(ids))
	for _, id := range ids {
		out = append(out, m.Usage(id))
	}
	return out
}

func (m *Manager) loadTraffic() error {
	m.trafficMu.Lock()
	path := m.trafficPath
	m.trafficMu.Unlock()
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var f trafficFile
	if err := json.Unmarshal(data, &f); err != nil {
		return err
	}
	for id, e := range f.Nodes {
		m.getUsage(id).fromEntry(e)
	}
	return nil
}

func (m *Manager) trafficLoop(stop chan struct{}) {
	ticker := time.NewTicker(trafficSaveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if err := m.SaveTraffic(); err != nil {
				m.log.Warn("保存流量统计失败", "err", err)
			}
		case <-stop:
			return
		}
	}
}

// atomicWriteFile 先写临时文件再 rename，避免崩溃留下半写文件。
func atomicWriteFile(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
