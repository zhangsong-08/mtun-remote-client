// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"sync/atomic"
	"time"
)

// Session 是当前正在转发的一条外部连接，供管理面板实时展示与断开。
type Session struct {
	ID      string    `json:"id"`
	Node    string    `json:"node"`
	Rule    string    `json:"rule"`
	Remote  string    `json:"remote,omitempty"`
	Started time.Time `json:"started"`
	Bytes   int64     `json:"bytes"`
}

// sessionEntry 保存会话状态与入站连接句柄；Bytes 用原子量累计，快照读取不加锁。
type sessionEntry struct {
	id      string
	node    string
	rule    string
	remote  string
	started time.Time
	bytes   atomic.Int64
	conn    net.Conn
}

// addSession 登记一条新连接，返回会话 ID（节点不在管理范围内时为 ""）。
func (m *Manager) addSession(nodeID, ruleName string, conn net.Conn) string {
	if m == nil {
		return ""
	}
	remote := ""
	if a := conn.RemoteAddr(); a != nil {
		remote = a.String()
	}
	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()
	if m.sessions == nil {
		m.sessions = map[string]*sessionEntry{}
	}
	m.sessionSeq++
	id := nodeID + ":" + strconv.FormatUint(m.sessionSeq, 10)
	m.sessions[id] = &sessionEntry{
		id: id, node: nodeID, rule: ruleName, remote: remote,
		started: m.now(), conn: conn,
	}
	return id
}

// removeSession 注销已结束的会话。
func (m *Manager) removeSession(id string) {
	if m == nil || id == "" {
		return
	}
	m.sessionMu.Lock()
	delete(m.sessions, id)
	m.sessionMu.Unlock()
}

// addSessionBytes 累计会话转发字节数（双向合计）。
func (m *Manager) addSessionBytes(id string, n int64) {
	if m == nil || id == "" || n == 0 {
		return
	}
	m.sessionMu.Lock()
	e := m.sessions[id]
	m.sessionMu.Unlock()
	if e != nil {
		e.bytes.Add(n)
	}
}

// Sessions 返回当前会话快照，按开始时间倒序排列。
func (m *Manager) Sessions() []Session {
	if m == nil {
		return nil
	}
	m.sessionMu.Lock()
	out := make([]Session, 0, len(m.sessions))
	for _, e := range m.sessions {
		out = append(out, Session{
			ID: e.id, Node: e.node, Rule: e.rule, Remote: e.remote,
			Started: e.started, Bytes: e.bytes.Load(),
		})
	}
	m.sessionMu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].Started.Equal(out[j].Started) {
			return out[i].ID < out[j].ID
		}
		return out[i].Started.After(out[j].Started)
	})
	return out
}

// CloseSession 主动断开指定会话的入站连接，转发 goroutine 会随之退出并注销。
func (m *Manager) CloseSession(id string) error {
	if m == nil {
		return fmt.Errorf("会话管理未启用")
	}
	m.sessionMu.Lock()
	e, ok := m.sessions[id]
	delete(m.sessions, id)
	m.sessionMu.Unlock()
	if !ok {
		return fmt.Errorf("会话 %s 不存在或已结束", id)
	}
	if e.conn != nil {
		return e.conn.Close()
	}
	return nil
}
