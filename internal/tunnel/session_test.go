// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"net"
	"sync"
	"testing"
	"time"
)

// T3：会话登记、字节累计、注销与快照排序。
func TestSessionRegistry(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	base := time.Date(2026, 11, 24, 12, 0, 0, 0, time.Local)
	m.now = func() time.Time { return base }

	c1, p1 := net.Pipe()
	defer p1.Close()
	c2, p2 := net.Pipe()
	defer p2.Close()

	id1 := m.addSession("n1", "web", c1)
	id2 := m.addSession("n2", "db", c2)
	if id1 == "" || id2 == "" || id1 == id2 {
		t.Fatalf("会话 ID 非法: %q %q", id1, id2)
	}
	m.addSessionBytes(id1, 100)
	m.addSessionBytes(id1, 50)
	m.addSessionBytes(id2, 7)

	list := m.Sessions()
	if len(list) != 2 {
		t.Fatalf("应有 2 条会话，实际 %d", len(list))
	}
	byID := map[string]Session{}
	for _, s := range list {
		byID[s.ID] = s
	}
	if got := byID[id1].Bytes; got != 150 {
		t.Fatalf("会话字节累计错误: %d", got)
	}
	if byID[id1].Node != "n1" || byID[id1].Rule != "web" {
		t.Fatalf("会话归属错误: %+v", byID[id1])
	}
	if !byID[id2].Started.Equal(base) {
		t.Fatalf("开始时间错误: %v", byID[id2].Started)
	}

	m.removeSession(id1)
	if list := m.Sessions(); len(list) != 1 || list[0].ID != id2 {
		t.Fatalf("注销后应只剩 id2: %+v", list)
	}
}

// T3：CloseSession 主动断开底层连接并从注册表移除；重复关闭返回错误。
func TestCloseSession(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	c1, peer := net.Pipe()
	defer peer.Close()
	id := m.addSession("n", "r", c1)

	if err := m.CloseSession(id); err != nil {
		t.Fatalf("关闭会话失败: %v", err)
	}
	if len(m.Sessions()) != 0 {
		t.Fatal("关闭后会话应被移除")
	}
	// 对端应读到 EOF。
	peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peer.Read(make([]byte, 1)); err == nil {
		t.Fatal("连接应已被关闭")
	}
	if err := m.CloseSession(id); err == nil {
		t.Fatal("重复关闭应返回错误")
	}
}

// T3：并发登记/注销/累计不应数据竞争或丢失（配合 -race 运行）。
func TestSessionConcurrency(t *testing.T) {
	m := newTestManager()
	defer m.Close()
	const workers = 8
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, peer := net.Pipe()
			id := m.addSession("n", "r", c)
			for j := 0; j < 100; j++ {
				m.addSessionBytes(id, 1)
				_ = m.Sessions()
			}
			m.removeSession(id)
			_ = c.Close()
			_ = peer.Close()
		}()
	}
	wg.Wait()
	if list := m.Sessions(); len(list) != 0 {
		t.Fatalf("全部注销后应为空，实际 %d", len(list))
	}
}
