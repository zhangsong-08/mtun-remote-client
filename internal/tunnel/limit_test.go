// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"mtun/internal/netx"
)

// transferThroughLimiter 用 netx.SpliceCountedLimited 经过限流器传输 payload，返回耗时。
func transferThroughLimiter(payload []byte, lim netx.RateLimiter) (time.Duration, error) {
	a1, a2 := net.Pipe()
	b1, b2 := net.Pipe()
	defer a2.Close()
	defer b2.Close()

	go func() {
		_, _ = a2.Write(payload)
		_ = a2.Close()
	}()
	spliceDone := make(chan struct{})
	go func() {
		netx.SpliceCountedLimited(b1, a1, nil, lim)
		close(spliceDone)
	}()
	start := time.Now()
	got, err := io.ReadAll(b2)
	elapsed := time.Since(start)
	if err != nil {
		return elapsed, err
	}
	if len(got) != len(payload) {
		return elapsed, fmt.Errorf("字节数不匹配: got %d want %d", len(got), len(payload))
	}
	<-spliceDone
	return elapsed, nil
}

// TR-5.1：配置 BandwidthMbps 后，总吞吐量被限制在上限附近（不会瞬时完成）。
// 负载须远大于令牌桶的 1 秒突发容量（2 Mbps 下约 244 KB），否则会被突发一次性放行。
func TestBandwidthLimitThrottlesThroughput(t *testing.T) {
	const mbps = 2                    // 2 Mbps = 250 KB/s，突发容量 ~244 KB
	payload := make([]byte, 768*1024) // 768 KB：突发放行 ~244 KB，其余 ~524 KB 限速 ≈ 2.1s
	lim := newTokenBucket(mbps, time.Now)

	elapsed, err := transferThroughLimiter(payload, lim)
	if err != nil {
		t.Fatalf("传输失败: %v", err)
	}
	if elapsed < 1*time.Second {
		t.Fatalf("限速未生效：768KB@2Mbps 仅用时 %v（应明显慢于不限速）", elapsed)
	}
	if elapsed > 15*time.Second {
		t.Fatalf("限速过慢：768KB@2Mbps 用时 %v", elapsed)
	}
}

// TR-5.2：未配置带宽（nil 限流器）时走原直 copy 路径，吞吐量不退化。
func TestBandwidthUnlimitedIsFast(t *testing.T) {
	payload := make([]byte, 200*1024)
	elapsed, err := transferThroughLimiter(payload, nil)
	if err != nil {
		t.Fatalf("传输失败: %v", err)
	}
	if elapsed > 300*time.Millisecond {
		t.Fatalf("不限速路径异常慢：200KB 用时 %v", elapsed)
	}
}

// TR-5.1：节点级共享——多个并发连接共用同一个桶，合计带宽不超过上限。
func TestBandwidthLimitSharedAcrossConnections(t *testing.T) {
	const mbps = 2 // 250 KB/s，突发 ~244 KB
	lim := newTokenBucket(mbps, time.Now)
	const flows = 3
	const perFlow = 256 * 1024 // 总 768 KB，共用同一桶，理论 ~2.1s

	errs := make([]error, flows)
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < flows; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = transferThroughLimiter(make([]byte, perFlow), lim)
		}(i)
	}
	wg.Wait()
	elapsed := time.Since(start)
	for i, e := range errs {
		if e != nil {
			t.Fatalf("flow %d 传输失败: %v", i, e)
		}
	}
	if elapsed < 1*time.Second {
		t.Fatalf("共享限速未生效：3 路合计 768KB@2Mbps 仅用时 %v", elapsed)
	}
}

// TR-5.1：限流器可动态调整速率（策略变更无需重建连接）。
func TestTokenBucketSetRate(t *testing.T) {
	lim := newTokenBucket(1, time.Now)
	if lim.mbps != 1 {
		t.Fatalf("初始速率错误: %d", lim.mbps)
	}
	lim.setRate(10)
	if lim.mbps != 10 {
		t.Fatalf("调整后速率错误: %d", lim.mbps)
	}
	if lim.tokens > lim.capacity {
		t.Fatalf("调大速率后令牌数不应超过容量")
	}
}

// Manager.ruleLimiterFor：按节点+规则名复用桶；不同规则/节点互相独立。
func TestManagerRuleLimiterFor(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	if m.ruleLimiterFor("n", "r", 0) != nil {
		t.Fatal("mbps<=0 应返回 nil")
	}
	l1 := m.ruleLimiterFor("n", "r", 5)
	if l2 := m.ruleLimiterFor("n", "r", 5); l2 != l1 {
		t.Fatal("同节点同规则应复用同一限流器")
	}
	if other := m.ruleLimiterFor("n", "r2", 5); other == l1 {
		t.Fatal("不同规则应使用独立限流器")
	}
	if other := m.ruleLimiterFor("n2", "r", 5); other == l1 {
		t.Fatal("不同节点的同名规则应使用独立限流器")
	}
	if l3 := m.ruleLimiterFor("n", "r", 10); l3 != l1 {
		t.Fatal("速率变化应复用并调整现有桶")
	}
	if got := l1.(*tokenBucket).mbps; got != 10 {
		t.Fatalf("速率应更新为 10，实际 %d", got)
	}
}

// combinedLimiter：两级限速同时扣减，等待时长取较大者。
func TestCombinedLimiterTakesMax(t *testing.T) {
	now := time.Now()
	slow := newTokenBucket(1, func() time.Time { return now })
	fast := newTokenBucket(100, func() time.Time { return now })
	c := combinedLimiter{a: slow, b: fast}

	const n = 512 * 1024 // 慢桶 1 Mbps 下约需 4.2s
	if d := c.Take(n); d < 3*time.Second {
		t.Fatalf("应受慢桶约束（约 4s），实际 %v", d)
	}
	if slow.tokens >= slow.capacity {
		t.Fatal("慢桶应已被扣减")
	}
	if fast.tokens >= fast.capacity {
		t.Fatal("快桶也应被扣减")
	}
}

// Manager.limiterFor：mbps<=0 返回 nil（不限速）；同节点复用同一桶。
func TestManagerLimiterFor(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	if m.limiterFor("n", 0) != nil {
		t.Fatal("mbps<=0 应返回 nil")
	}
	l1 := m.limiterFor("n", 5)
	l2 := m.limiterFor("n", 5)
	if l1 != l2 {
		t.Fatal("同节点同速率应复用同一限流器")
	}
	l3 := m.limiterFor("n", 10)
	if l3 != l1 {
		t.Fatal("同节点应复用并动态调整速率，而非新建桶")
	}
	if l1.(*tokenBucket).mbps != 10 {
		t.Fatalf("速率应已更新为 10，实际 %d", l1.(*tokenBucket).mbps)
	}
}
