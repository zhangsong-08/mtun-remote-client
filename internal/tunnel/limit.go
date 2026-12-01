// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"sync"
	"time"

	"mtun/internal/netx"
)

// 1 Mbps = 1,000,000 bit/s = 125,000 byte/s。
const bytesPerSecPerMbps = 125_000

// 令牌桶最小突发容量，保证单次 io.Copy 写入不会被切得过碎。
const minBurst = 32 * 1024

// tokenBucket 是节点级共享限速器：同一节点的所有转发连接共用一个桶，
// 使该节点合计带宽不超过上限。实现 netx.RateLimiter。
type tokenBucket struct {
	mu       sync.Mutex
	mbps     int
	rate     float64 // 每纳秒补充的字节数
	capacity float64 // 桶容量（字节），即可突发量
	tokens   float64
	last     time.Time
	now      func() time.Time
}

func newTokenBucket(mbps int, now func() time.Time) *tokenBucket {
	rate := float64(mbps) * bytesPerSecPerMbps / float64(time.Second)
	capacity := float64(mbps) * bytesPerSecPerMbps // 约 1 秒突发
	if capacity < minBurst {
		capacity = minBurst
	}
	t := now()
	return &tokenBucket{
		mbps: mbps, rate: rate, capacity: capacity,
		tokens: capacity, last: t, now: now,
	}
}

func (tb *tokenBucket) setRate(mbps int) {
	tb.mu.Lock()
	defer tb.mu.Unlock()
	tb.mbps = mbps
	tb.rate = float64(mbps) * bytesPerSecPerMbps / float64(time.Second)
	tb.capacity = float64(mbps) * bytesPerSecPerMbps
	if tb.capacity < minBurst {
		tb.capacity = minBurst
	}
	if tb.tokens > tb.capacity {
		tb.tokens = tb.capacity
	}
}

// Take 申请 n 字节的令牌，返回需要等待的时长（0 表示立即可写）。线程安全。
func (tb *tokenBucket) Take(n int) time.Duration {
	if n <= 0 {
		return 0
	}
	tb.mu.Lock()
	now := tb.now()
	elapsed := now.Sub(tb.last)
	tb.last = now
	tb.tokens += float64(elapsed) * tb.rate
	if tb.tokens > tb.capacity {
		tb.tokens = tb.capacity
	}
	if tb.tokens >= float64(n) {
		tb.tokens -= float64(n)
		tb.mu.Unlock()
		return 0
	}
	need := float64(n) - tb.tokens
	wait := time.Duration(need / tb.rate)
	tb.tokens = 0
	tb.last = now.Add(wait) // 预支时间轴，使后续请求串行排队
	tb.mu.Unlock()
	return wait
}

// limiterFor 返回节点的共享限速器；mbps<=0 时返回 nil（不限速）。
// 策略变更时会动态调整现有桶的速率，无需重建连接。
func (m *Manager) limiterFor(id string, mbps int) netx.RateLimiter {
	if mbps <= 0 {
		return nil
	}
	m.limitersMu.Lock()
	defer m.limitersMu.Unlock()
	l, ok := m.limiters[id]
	if !ok {
		l = newTokenBucket(mbps, m.now)
		m.limiters[id] = l
	} else if l.mbps != mbps {
		l.setRate(mbps)
	}
	return l
}

// ruleLimiterFor 返回规则级共享限速器；同一节点同名规则的所有连接共用一个桶。
// mbps<=0 时返回 nil（不限速），策略变更时动态调整现有桶。
func (m *Manager) ruleLimiterFor(nodeID, ruleName string, mbps int) netx.RateLimiter {
	if mbps <= 0 {
		return nil
	}
	key := ruleKey(nodeID, ruleName)
	m.limitersMu.Lock()
	defer m.limitersMu.Unlock()
	l, ok := m.ruleLimiters[key]
	if !ok {
		l = newTokenBucket(mbps, m.now)
		m.ruleLimiters[key] = l
	} else if l.mbps != mbps {
		l.setRate(mbps)
	}
	return l
}

func ruleKey(nodeID, ruleName string) string {
	return nodeID + "\x00" + ruleName
}

// combinedLimiter 同时受节点级与规则级约束：两个桶各自扣减令牌，
// 等待时长取较大者，从而同时满足两级上限。
type combinedLimiter struct {
	a, b netx.RateLimiter
}

func (c combinedLimiter) Take(n int) time.Duration {
	wa := c.a.Take(n)
	wb := c.b.Take(n)
	if wb > wa {
		return wb
	}
	return wa
}
