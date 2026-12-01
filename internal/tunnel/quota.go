// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"mtun/internal/access"
)

const bytesPerMB = 1024 * 1024

// QuotaExceeded 判断节点当前用量是否已达到任一有效配额。
// 达到配额（>=）即拒绝新连接；配额为 0 表示该项不限。
func QuotaExceeded(s UsageSnapshot, p access.Policy) bool {
	if p.QuotaDailyMB > 0 && s.DayBytes >= p.QuotaDailyMB*bytesPerMB {
		return true
	}
	if p.QuotaWeeklyMB > 0 && s.WeeklyBytes >= p.QuotaWeeklyMB*bytesPerMB {
		return true
	}
	if p.QuotaMonthlyMB > 0 && s.MonthlyBytes >= p.QuotaMonthlyMB*bytesPerMB {
		return true
	}
	return false
}

// SetPolicyProvider 注入按节点查询访问策略（含配额/带宽）的函数。
// 传 nil 表示不启用配额与带宽限制（默认）。
func (m *Manager) SetPolicyProvider(fn func(string) access.Policy) {
	m.policyMu.Lock()
	m.policy = fn
	m.policyMu.Unlock()
}

// policyOf 返回节点当前策略；未注入提供者时返回零值（不限）。
func (m *Manager) policyOf(id string) access.Policy {
	m.policyMu.Lock()
	fn := m.policy
	m.policyMu.Unlock()
	if fn == nil {
		return access.Policy{}
	}
	return fn(id)
}
