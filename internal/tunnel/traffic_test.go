// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TR-3.1: 用量落盘后，新 Manager 重载能恢复相同计数。
func TestTrafficPersistRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "srv.traffic.json")
	day := time.Date(2026, 11, 24, 12, 0, 0, 0, time.Local)

	m1 := newTestManager()
	defer m1.Close()
	m1.now = func() time.Time { return day }
	if err := m1.SetTrafficPath(path); err != nil {
		t.Fatal(err)
	}
	m1.addUsage("n", 100, day)
	m1.addUsage("n", 250, day)
	if err := m1.SaveTraffic(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	js := string(data)
	for _, key := range []string{"day_bytes", "week_start", "monthly_bytes", "total_bytes"} {
		if !strings.Contains(js, key) {
			t.Fatalf("traffic.json 缺字段 %s: %s", key, js)
		}
	}

	m2 := newTestManager()
	defer m2.Close()
	m2.now = func() time.Time { return day }
	if err := m2.SetTrafficPath(path); err != nil {
		t.Fatal(err)
	}
	s := m2.Usage("n")
	if s.DayBytes != 350 || s.WeeklyBytes != 350 || s.MonthlyBytes != 350 || s.TotalBytes != 350 {
		t.Fatalf("重载后用量不符: %+v", s)
	}
}

// TR-3.2: 重载后跨日产生新流量，当期计数归零重计，总量不重置，且持久化反映归零。
func TestTrafficRolloverAfterReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "srv.traffic.json")
	day1 := time.Date(2026, 11, 24, 23, 0, 0, 0, time.Local)
	day2 := time.Date(2026, 11, 25, 1, 0, 0, 0, time.Local)

	m1 := newTestManager()
	defer m1.Close()
	m1.now = func() time.Time { return day1 }
	if err := m1.SetTrafficPath(path); err != nil {
		t.Fatal(err)
	}
	m1.addUsage("n", 100, day1)
	if err := m1.SaveTraffic(); err != nil {
		t.Fatal(err)
	}

	m2 := newTestManager()
	defer m2.Close()
	m2.now = func() time.Time { return day2 }
	if err := m2.SetTrafficPath(path); err != nil {
		t.Fatal(err)
	}
	m2.addUsage("n", 50, day2) // 跨日后首笔流量触发归零
	s := m2.Usage("n")
	if s.DayBytes != 50 {
		t.Fatalf("跨日后日计数应归零重计为 50，实际 %d", s.DayBytes)
	}
	if s.TotalBytes != 150 {
		t.Fatalf("总量不应重置，期望 150 实际 %d", s.TotalBytes)
	}

	if err := m2.SaveTraffic(); err != nil {
		t.Fatal(err)
	}
	m3 := newTestManager()
	defer m3.Close()
	m3.now = func() time.Time { return day2 }
	if err := m3.SetTrafficPath(path); err != nil {
		t.Fatal(err)
	}
	if got := m3.Usage("n"); got.DayBytes != 50 || got.TotalBytes != 150 {
		t.Fatalf("归零后持久化重载不符: %+v", got)
	}
}

// 损坏的 traffic.json 不应阻塞服务：加载报错，统计从空开始。
func TestTrafficLoadCorruptIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "srv.traffic.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := newTestManager()
	defer m.Close()
	if err := m.SetTrafficPath(path); err == nil {
		t.Fatal("损坏文件应返回加载错误")
	}
	if s := m.Usage("x"); s.DayBytes != 0 || s.TotalBytes != 0 {
		t.Fatalf("损坏后应从空统计开始: %+v", s)
	}
}
