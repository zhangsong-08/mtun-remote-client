// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"testing"
	"time"
)

// T4：两次采样之间的增量按分钟聚合，汇总序列等于各节点合计。
func TestUsageHistoryIncrement(t *testing.T) {
	m := newTestManager()
	defer m.Close()

	t0 := time.Date(2026, 11, 24, 12, 0, 0, 0, time.Local)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)

	m.now = func() time.Time { return t0 }
	m.addUsage("a", 1024*1024, t0) // 1 MB
	m.sampleUsageHistory()
	m.now = func() time.Time { return t1 }
	m.addUsage("a", 2*1024*1024, t1) // 再 2 MB
	m.addUsage("b", 3*1024*1024, t1) // b 节点 3 MB
	m.sampleUsageHistory()

	a := m.UsageHistory("a")
	if len(a) != 2 {
		t.Fatalf("a 应有 2 个采样点，实际 %d", len(a))
	}
	if a[0].MB != 0 {
		t.Fatalf("首点增量应为 0，实际 %v", a[0].MB)
	}
	if a[1].MB != 2 {
		t.Fatalf("a 第二点应新增 2MB，实际 %v", a[1].MB)
	}
	if a[1].At != t1.Unix() {
		t.Fatalf("采样时间不符: %d", a[1].At)
	}

	all := m.UsageHistory("")
	if len(all) != 2 || all[1].MB != 5 {
		t.Fatalf("汇总第二点应为 5MB，实际 %+v", all)
	}

	if got := m.UsageHistory("missing"); len(got) != 0 {
		t.Fatalf("未知节点应返回空序列，实际 %d", len(got))
	}
	m.now = func() time.Time { return t2 }
	m.sampleUsageHistory()
	if got := m.UsageHistory("a"); len(got) != 3 || got[2].MB != 0 {
		t.Fatalf("无流量分钟应记 0，实际 %+v", got)
	}
}

// T4：环形缓冲写满后只保留最近 historyPoints 个点，且不出现负增量。
func TestUsageHistoryRingWrap(t *testing.T) {
	var h usageHistory
	for i := 0; i < historyPoints+10; i++ {
		h.push(int64(i), int64(i)*1024)
	}
	pts := h.points()
	if len(pts) != historyPoints {
		t.Fatalf("应只保留 %d 个点，实际 %d", historyPoints, len(pts))
	}
	if pts[0].At != 10 {
		t.Fatalf("最旧点应为第 10 次采样，实际 %d", pts[0].At)
	}
	for i, p := range pts {
		if p.MB < 0 {
			t.Fatalf("第 %d 点出现负增量 %v", i, p.MB)
		}
	}
}
