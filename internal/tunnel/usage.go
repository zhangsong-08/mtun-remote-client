// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"sync"
	"time"
)

// UsageSnapshot 是节点某一时刻的流量用量快照（字节）。
type UsageSnapshot struct {
	NodeID       string
	DayBytes     int64
	WeeklyBytes  int64
	MonthlyBytes int64
	TotalBytes   int64
	DayStart     time.Time
	WeekStart    time.Time
	MonthStart   time.Time
}

// trafficEntry 是 nodeUsage 的可序列化形态（用于持久化到 traffic.json）。
type trafficEntry struct {
	DayStart     int64 `json:"day_start"`
	WeekStart    int64 `json:"week_start"`
	MonthStart   int64 `json:"month_start"`
	DayBytes     int64 `json:"day_bytes"`
	WeeklyBytes  int64 `json:"weekly_bytes"`
	MonthlyBytes int64 `json:"monthly_bytes"`
	TotalBytes   int64 `json:"total_bytes"`
}

// nodeUsage 记录单个节点的周期用量，线程安全。
// 周期锚点（本地时区）：日 = 自然日 0 点；周 = 周一 0 点；月 = 1 号 0 点。
type nodeUsage struct {
	mu                              sync.Mutex
	dayStart, weekStart, monthStart int64 // 对应周期起点的 Unix 秒
	dayBytes, weekBytes, monthBytes int64
	totalBytes                      int64
}

// roll 若 now 跨越某周期边界，则把该周期计数器归零并更新边界。调用方必须持有 u.mu。
func (u *nodeUsage) roll(now time.Time) {
	ds := dayStart(now).Unix()
	if u.dayStart != ds {
		u.dayBytes = 0
		u.dayStart = ds
	}
	ws := weekStart(now).Unix()
	if u.weekStart != ws {
		u.weekBytes = 0
		u.weekStart = ws
	}
	ms := monthStart(now).Unix()
	if u.monthStart != ms {
		u.monthBytes = 0
		u.monthStart = ms
	}
}

// add 累计 n 字节，并在跨越周期边界时把对应计数器归零。
func (u *nodeUsage) add(n int64, now time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.roll(now)
	u.dayBytes += n
	u.weekBytes += n
	u.monthBytes += n
	u.totalBytes += n
}

// snapshot 返回当前用量快照（值拷贝）；读取时也会先执行周期归零，保证读数为当前周期。
func (u *nodeUsage) snapshot(id string, now time.Time) UsageSnapshot {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.roll(now)
	return UsageSnapshot{
		NodeID:       id,
		DayBytes:     u.dayBytes,
		WeeklyBytes:  u.weekBytes,
		MonthlyBytes: u.monthBytes,
		TotalBytes:   u.totalBytes,
		DayStart:     time.Unix(u.dayStart, 0).Local(),
		WeekStart:    time.Unix(u.weekStart, 0).Local(),
		MonthStart:   time.Unix(u.monthStart, 0).Local(),
	}
}

func (u *nodeUsage) toEntry() trafficEntry {
	u.mu.Lock()
	defer u.mu.Unlock()
	return trafficEntry{
		DayStart:     u.dayStart,
		WeekStart:    u.weekStart,
		MonthStart:   u.monthStart,
		DayBytes:     u.dayBytes,
		WeeklyBytes:  u.weekBytes,
		MonthlyBytes: u.monthBytes,
		TotalBytes:   u.totalBytes,
	}
}

func (u *nodeUsage) fromEntry(e trafficEntry) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.dayStart, u.weekStart, u.monthStart = e.DayStart, e.WeekStart, e.MonthStart
	u.dayBytes, u.weekBytes, u.monthBytes = e.DayBytes, e.WeeklyBytes, e.MonthlyBytes
	u.totalBytes = e.TotalBytes
}

// dayStart 返回 now 所在自然日的本地 0 点。
func dayStart(now time.Time) time.Time {
	y, m, d := now.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, now.Location())
}

// weekStart 返回 now 所在周周一的本地 0 点。
func weekStart(now time.Time) time.Time {
	ds := dayStart(now)
	offset := (int(ds.Weekday()) + 6) % 7 // Sunday(0) -> 6，Monday(1) -> 0
	return ds.AddDate(0, 0, -offset)
}

// monthStart 返回 now 所在月 1 号的本地 0 点。
func monthStart(now time.Time) time.Time {
	y, m, _ := now.Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, now.Location())
}
