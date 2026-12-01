// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"io"
	"net"
	"testing"

	"github.com/hashicorp/yamux"

	"mtun/pkg/proto"
)

func testYamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.EnableKeepAlive = false
	return cfg
}

// TR-8.1 / TR-8.2：留空端口分配到 10010-20000，互不重复，
// 且不占用显式端口或其他节点已用端口。
func TestAllocatePortsRangeAndUniqueness(t *testing.T) {
	m := newTestManager()
	m.mu.Lock()
	m.nodes["other"] = &node{id: "other", specs: []proto.PublishRule{{Name: "x", Listen: 10010}}}
	m.mu.Unlock()

	specs := []proto.PublishRule{
		{Name: "a", Listen: 0},
		{Name: "b", Listen: 0},
		{Name: "c", Listen: 0},
		{Name: "d", Listen: 10011}, // 显式端口应保持不变
	}
	m.mu.Lock()
	allocated, err := m.allocatePortsLocked(specs)
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if !allocated {
		t.Fatal("应发生自动分配")
	}
	seen := map[int]string{}
	for _, s := range specs {
		if s.Listen < autoPortMin || s.Listen > autoPortMax {
			t.Fatalf("规则 %s 端口 %d 不在 %d-%d", s.Name, s.Listen, autoPortMin, autoPortMax)
		}
		if s.Name == "d" && s.Listen != 10011 {
			t.Fatalf("显式端口不应被修改，实际 %d", s.Listen)
		}
		if owner, dup := seen[s.Listen]; dup {
			t.Fatalf("端口 %d 被 %s 和 %s 重复分配", s.Listen, owner, s.Name)
		}
		seen[s.Listen] = s.Name
	}
	if _, hit := seen[10010]; hit {
		t.Fatal("不应分配已被其他节点占用的端口 10010")
	}
	if owner, hit := seen[10011]; !hit || owner != "d" {
		t.Fatal("显式端口 10011 应保留且不被自动分配复用")
	}
}

// 自动分配须避开服务端本地发布规则占用的端口（这些监听对 Manager 不可见）。
func TestAllocatePortsSkipsReservedPorts(t *testing.T) {
	m := newTestManager()
	// 把整个自动分配段除 10010 外都登记为保留端口，则唯一可选只能是 10010。
	reserved := make([]int, 0, autoPortMax-autoPortMin)
	reserved = append(reserved, 10011)
	for p := autoPortMin; p <= autoPortMax; p++ {
		if p != 10010 && p != 10011 {
			reserved = append(reserved, p)
		}
	}
	m.SetReservedPorts(reserved)

	specs := []proto.PublishRule{{Name: "a", Listen: 0}}
	m.mu.Lock()
	_, err := m.allocatePortsLocked(specs)
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if specs[0].Listen != 10010 {
		t.Fatalf("应跳过保留端口 10011，只能分配 10010，实际 %d", specs[0].Listen)
	}
}

func TestRegisterAllocatesAutoPort(t *testing.T) {
	m := newTestManager()
	defer m.Close()

	c1, _ := net.Pipe()
	sess, err := yamux.Server(c1, testYamuxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	in := []proto.PublishRule{{Name: "web", Listen: 0, Proto: "tcp", Target: "127.0.0.1:80"}}
	statuses, err := m.Register("n1", sess, in)
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 1 {
		t.Fatalf("期望 1 条状态，实际 %d", len(statuses))
	}
	p := statuses[0].Listen
	if p < autoPortMin || p > autoPortMax {
		t.Fatalf("分配端口 %d 不在 %d-%d", p, autoPortMin, autoPortMax)
	}
	got := m.RuleSpecs("n1")
	if len(got) != 1 || got[0].Listen != p {
		t.Fatalf("RuleSpecs 未回填分配端口: %+v", got)
	}
	// 调用方入参不应被修改（Register 内部做了防御性拷贝）。
	if in[0].Listen != 0 {
		t.Fatalf("调用方入参被污染: listen=%d", in[0].Listen)
	}
}

// TR-10.2: 两条显式同端口规则跨节点冲突时 validateRules 报错；显式端口允许越界。
func TestValidateRulesExplicitConflict(t *testing.T) {
	m := newTestManager()
	defer m.Close()

	m.mu.Lock()
	m.nodes["a"] = &node{id: "a", specs: []proto.PublishRule{{Name: "x", Listen: 10100}}}
	m.mu.Unlock()

	// 跨节点同显式端口 → 冲突
	if err := m.validateRules("b", []proto.PublishRule{{Name: "y", Listen: 10100}}); err == nil {
		t.Fatal("跨节点相同显式端口应冲突")
	}
	// 显式端口允许超出自动分配段（10010-20000），只要在 10000-65535 内。
	for _, p := range []int{10000, 10009, 20001, 65535} {
		if err := m.validateRules("b", []proto.PublishRule{{Name: "y", Listen: p}}); err != nil {
			t.Fatalf("显式端口 %d 应允许: %v", p, err)
		}
	}
	// Listen==0 不触发冲突校验
	if err := m.validateRules("b", []proto.PublishRule{{Name: "y", Listen: 0}}); err != nil {
		t.Fatalf("Listen=0 应通过校验: %v", err)
	}
}

// 自动分配段可由管理员通过 publish.port_range 调整；未配置时回落到 10010-20000。
func TestAllocatePortsUsesConfiguredRange(t *testing.T) {
	m := newTestManagerRange("12000-12005")
	defer m.Close()
	specs := []proto.PublishRule{{Name: "a", Listen: 0}}
	m.mu.Lock()
	_, err := m.allocatePortsLocked(specs)
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if specs[0].Listen < 12000 || specs[0].Listen > 12005 {
		t.Fatalf("应分配在配置段 12000-12005，实际 %d", specs[0].Listen)
	}

	def := newTestManagerRange("")
	defer def.Close()
	def.mu.Lock()
	lo, hi := def.autoRange()
	def.mu.Unlock()
	if lo != autoPortMin || hi != autoPortMax {
		t.Fatalf("未配置时应回落默认段，实际 %d-%d", lo, hi)
	}
}

func TestHasAutoPort(t *testing.T) {
	if HasAutoPort(nil) {
		t.Fatal("空列表不应含自动端口")
	}
	if HasAutoPort([]proto.PublishRule{{Name: "a", Listen: 10010}}) {
		t.Fatal("显式端口不应判定为自动端口")
	}
	if !HasAutoPort([]proto.PublishRule{{Name: "a", Listen: 10010}, {Name: "b", Listen: 0}}) {
		t.Fatal("含 Listen==0 应判定为自动端口")
	}
}
