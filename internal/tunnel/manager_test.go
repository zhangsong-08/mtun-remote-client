// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"mtun/pkg/proto"
)

func newTestManager() *Manager {
	return newTestManagerRange("10010-20000")
}

func newTestManagerRange(portRange string) *Manager {
	return NewManager(slog.New(slog.NewTextHandler(io.Discard, nil)), portRange)
}

func TestBanState(t *testing.T) {
	m := newTestManager()
	if _, _, banned := m.BanState("n"); banned {
		t.Fatal("初始不应封禁")
	}
	until := time.Now().Add(time.Hour)
	m.SetBan("n", until, false)
	if !m.Banned("n") {
		t.Fatal("应处于封禁期")
	}
	gotUntil, permanent, banned := m.BanState("n")
	if !banned || permanent || gotUntil.Unix() != until.Unix() {
		t.Fatalf("BanState 不符: %v %v %v", gotUntil, permanent, banned)
	}
	m.SetBan("n", time.Time{}, true)
	if _, permanent, banned := m.BanState("n"); !banned || !permanent {
		t.Fatal("应为永久封禁")
	}
	m.Unban("n")
	if m.Banned("n") {
		t.Fatal("Unban 后不应封禁")
	}
	m.SetBan("old", time.Now().Add(-time.Second), false)
	if m.Banned("old") {
		t.Fatal("过期封禁应自动失效")
	}
}

func TestApplyRulesOffline(t *testing.T) {
	m := newTestManager()
	if _, err := m.ApplyRules("missing", nil); err == nil {
		t.Fatal("离线节点应返回错误")
	}
	if specs := m.RuleSpecs("missing"); specs != nil {
		t.Fatal("离线节点不应有规则")
	}
}

// T2：服务端权威校验规则级带宽/并发上限不能为负数。
func TestValidateRulesRejectsNegativeLimits(t *testing.T) {
	m := newTestManager()
	base := proto.PublishRule{Name: "r", Proto: "tcp", Listen: 10101, Target: "127.0.0.1:80"}
	for _, mutate := range []func(*proto.PublishRule){
		func(r *proto.PublishRule) { r.BandwidthMbps = -1 },
		func(r *proto.PublishRule) { r.MaxConns = -1 },
	} {
		s := base
		mutate(&s)
		if err := m.validateRules("n", []proto.PublishRule{s}); err == nil {
			t.Fatalf("负数上限应被拒绝: %+v", s)
		}
	}
	ok := base
	ok.BandwidthMbps, ok.MaxConns = 10, 20
	if err := m.validateRules("n", []proto.PublishRule{ok}); err != nil {
		t.Fatalf("合法上限应放行: %v", err)
	}
}

// T2：规则并发已达上限时 forward 立即关闭连接，且不改变活跃计数。
func TestForwardRejectsAtMaxConns(t *testing.T) {
	m := newTestManager()
	defer m.Close()

	m.mu.Lock()
	n := &node{id: "n", mgr: m, rules: map[string]*rule{}}
	m.nodes["n"] = n
	m.mu.Unlock()

	r := &rule{spec: proto.PublishRule{Name: "r"}}
	r.maxConns.Store(1)
	r.active.Store(1) // 模拟已有一个连接占用

	c1, c2 := net.Pipe()
	defer c2.Close()
	done := make(chan struct{})
	go func() {
		n.forward(r, c1)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("并发超限时 forward 未及时返回")
	}
	if got := r.active.Load(); got != 1 {
		t.Fatalf("被拒连接不应改变活跃计数，实际 %d", got)
	}
}

// T1：服务端必须显式拒绝 UDP，避免「填了 udp 却按 tcp 跑」的静默错误。
func TestValidateRulesRejectsUnsupportedProto(t *testing.T) {
	m := newTestManager()
	cases := []struct {
		proto string
		ok    bool
	}{
		{"", true},
		{"tcp", true},
		{"http", true},
		{"udp", false},
		{"UDP", false},
		{"bogus", false},
	}
	for _, c := range cases {
		specs := []proto.PublishRule{{Name: "r", Proto: c.proto, Listen: 10101, Target: "127.0.0.1:80"}}
		err := m.validateRules("n", specs)
		if c.ok && err != nil {
			t.Fatalf("协议 %q 应放行，实际报错: %v", c.proto, err)
		}
		if !c.ok && err == nil {
			t.Fatalf("协议 %q 应被拒绝，实际放行", c.proto)
		}
	}
}

func TestUsageAccumulation(t *testing.T) {
	m := newTestManager()
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.Local)
	m.now = func() time.Time { return now }
	m.addUsage("n", 100, now)
	m.addUsage("n", 250, now)
	s := m.Usage("n")
	if s.DayBytes != 350 || s.WeeklyBytes != 350 || s.MonthlyBytes != 350 || s.TotalBytes != 350 {
		t.Fatalf("用量累计不符: %+v", s)
	}
	if s.NodeID != "n" {
		t.Fatalf("节点 ID 不符: %s", s.NodeID)
	}
}

func TestUsageConcurrency(t *testing.T) {
	m := newTestManager()
	now := time.Now()
	m.now = func() time.Time { return now }
	const workers = 16
	const per = 1000
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < per; j++ {
				m.addUsage("n", 1, now)
			}
		}()
	}
	wg.Wait()
	s := m.Usage("n")
	want := int64(workers * per)
	if s.DayBytes != want || s.TotalBytes != want {
		t.Fatalf("并发累计丢失: 期望 %d，实际 day=%d total=%d", want, s.DayBytes, s.TotalBytes)
	}
}

func TestUsageRolloverDay(t *testing.T) {
	m := newTestManager()
	day1 := time.Date(2026, 11, 24, 23, 59, 0, 0, time.Local)
	m.addUsage("n", 100, day1)
	day2 := time.Date(2026, 11, 25, 0, 1, 0, 0, time.Local) // 跨日
	m.addUsage("n", 50, day2)
	m.now = func() time.Time { return day2 }
	s := m.Usage("n")
	if s.DayBytes != 50 {
		t.Fatalf("跨日后日计数应归零重计，期望 50 实际 %d", s.DayBytes)
	}
	if s.TotalBytes != 150 {
		t.Fatalf("累计总量不应被重置，期望 150 实际 %d", s.TotalBytes)
	}
}
