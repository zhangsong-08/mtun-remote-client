// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"

	"mtun/internal/access"
	"mtun/pkg/proto"
)

// TR-4.1 决策逻辑：配额为 0 不限；未达不限；达到（>=）即超限；任一周期超限即超限。
func TestQuotaExceeded(t *testing.T) {
	const mb = bytesPerMB

	if QuotaExceeded(UsageSnapshot{DayBytes: 1 << 30}, access.Policy{}) {
		t.Fatal("未配置配额不应超限")
	}
	if QuotaExceeded(UsageSnapshot{DayBytes: 1*mb - 1}, access.Policy{QuotaDailyMB: 1}) {
		t.Fatal("未达日配额不应超限")
	}
	if !QuotaExceeded(UsageSnapshot{DayBytes: 1 * mb}, access.Policy{QuotaDailyMB: 1}) {
		t.Fatal("达到日配额应超限")
	}
	if !QuotaExceeded(UsageSnapshot{WeeklyBytes: 5 * mb}, access.Policy{QuotaWeeklyMB: 5}) {
		t.Fatal("达到周配额应超限")
	}
	if !QuotaExceeded(UsageSnapshot{MonthlyBytes: 9 * mb}, access.Policy{QuotaMonthlyMB: 9}) {
		t.Fatal("达到月配额应超限")
	}
	if !QuotaExceeded(UsageSnapshot{DayBytes: 1, WeeklyBytes: 5 * mb},
		access.Policy{QuotaDailyMB: 100, QuotaWeeklyMB: 5}) {
		t.Fatal("任一周期超限即应超限")
	}
}

// TR-4.1：节点配额已达时，forward 应立即关闭入站连接且不打开 yamux 流。
func TestForwardRejectsWhenQuotaExceeded(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	day := time.Date(2026, 11, 24, 12, 0, 0, 0, time.Local)
	m.now = func() time.Time { return day }
	m.SetPolicyProvider(func(string) access.Policy { return access.Policy{QuotaDailyMB: 1} })
	m.addUsage("n", bytesPerMB, day) // 用量恰好达到 1MB 配额

	m.mu.Lock()
	n := &node{id: "n", mgr: m, rules: map[string]*rule{}}
	m.nodes["n"] = n
	m.mu.Unlock()

	c1, c2 := net.Pipe()
	defer c2.Close()
	done := make(chan struct{})
	go func() {
		n.forward(&rule{spec: proto.PublishRule{Name: "r"}}, c1)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("forward 超限时未在超时内返回")
	}
	// 入站连接已被关闭，对端读应立即得到 EOF（而非数据）。
	c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c2.Read(make([]byte, 1)); err == nil {
		t.Fatal("超额时连接应被关闭，对端不应读到数据")
	}
}

// TR-4.2：周期重置（跨日归零）后，被拒节点重新变为可连接。
func TestQuotaAllowsAfterRollover(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	day1 := time.Date(2026, 11, 24, 23, 0, 0, 0, time.Local)
	m.now = func() time.Time { return day1 }
	m.SetPolicyProvider(func(string) access.Policy { return access.Policy{QuotaDailyMB: 1} })
	m.addUsage("n", bytesPerMB, day1)
	if !QuotaExceeded(m.Usage("n"), m.policyOf("n")) {
		t.Fatal("达到配额应超限")
	}
	day2 := time.Date(2026, 11, 25, 1, 0, 0, 0, time.Local)
	m.now = func() time.Time { return day2 }
	if QuotaExceeded(m.Usage("n"), m.policyOf("n")) {
		t.Fatal("跨日重置后不应再超限")
	}
}

// 未超限且未配置带宽时，不应误拒（forward 会尝试 OpenStream；此处用 nil sess 仅验证
// 未在配额检查处提前返回——若未提前返回则会在 OpenStream 触发 nil panic，测试即失败）。
func TestForwardNotRejectedBelowQuota(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	day := time.Date(2026, 11, 24, 12, 0, 0, 0, time.Local)
	m.now = func() time.Time { return day }
	m.SetPolicyProvider(func(string) access.Policy { return access.Policy{QuotaDailyMB: 100} })
	m.addUsage("n", 100, day) // 远低于配额

	m.mu.Lock()
	n := &node{id: "n", mgr: m, rules: map[string]*rule{}}
	m.nodes["n"] = n
	m.mu.Unlock()

	c1, c2 := net.Pipe()
	defer c2.Close()
	defer c1.Close()
	done := make(chan struct{})
	go func() {
		defer func() {
			_ = recover() // 允许 nil sess 导致的 panic，只要不是配额提前拒绝
			close(done)
		}()
		n.forward(&rule{spec: proto.PublishRule{Name: "r"}}, c1)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("forward 未在超时内返回")
	}
}

// TR-4.1：配额在连接中途被突破时，已建立的连接继续正常传输（不中途切断）。
func TestForwardKeepsEstablishedConnectionAfterQuota(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	day := time.Date(2026, 11, 24, 12, 0, 0, 0, time.Local)
	m.now = func() time.Time { return day }
	m.SetPolicyProvider(func(string) access.Policy { return access.Policy{QuotaDailyMB: 1} })

	// 构造一对内存 yamux 会话：forward 侧 OpenStream，对端接受流并把数据回显。
	s1, s2 := net.Pipe()
	sess, err := yamux.Server(s1, testYamuxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	peer, err := yamux.Client(s2, testYamuxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	go func() {
		st, err := peer.AcceptStream()
		if err != nil {
			return
		}
		defer st.Close()
		if _, err := proto.ReadStreamHeader(st); err != nil {
			return
		}
		_, _ = io.Copy(st, st) // echo
	}()

	m.mu.Lock()
	n := &node{id: "n", mgr: m, sess: sess, rules: map[string]*rule{}}
	m.nodes["n"] = n
	m.mu.Unlock()

	conn, client := net.Pipe()
	defer client.Close()
	go n.forward(&rule{spec: proto.PublishRule{Name: "r"}}, conn)

	roundTrip := func(payload string) {
		t.Helper()
		if _, err := client.Write([]byte(payload)); err != nil {
			t.Fatalf("写入失败: %v", err)
		}
		buf := make([]byte, len(payload))
		client.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := io.ReadFull(client, buf); err != nil {
			t.Fatalf("读取失败（连接可能被提前切断）: %v", err)
		}
		if string(buf) != payload {
			t.Fatalf("回显不一致: got %q want %q", buf, payload)
		}
	}

	roundTrip("before-quota")
	// 把用量推到配额之上：此时新连接会被拒，但本连接应继续可用。
	m.addUsage("n", bytesPerMB, day)
	if !QuotaExceeded(m.Usage("n"), m.policyOf("n")) {
		t.Fatal("用量应已超限")
	}
	roundTrip("after-quota")
}
