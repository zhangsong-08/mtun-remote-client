// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package meshpolicy

import (
	"path/filepath"
	"testing"

	"mtun/pkg/proto"
)

func TestNormalizeSortsAndDedupes(t *testing.T) {
	p, err := Normalize(proto.MeshPolicy{
		AllowNodes: []string{" node-b ", "node-a", "node-b", ""},
		AllowCIDRs: []string{"192.168.1.0/24", "10.0.0.0/8", "10.0.0.0/8"},
		AllowPorts: []proto.PortRange{{From: 443}, {From: 8000, To: 8100}, {From: 8100, To: 8000}},
	})
	if err != nil {
		t.Fatalf("归一化失败: %v", err)
	}
	if len(p.AllowNodes) != 2 || p.AllowNodes[0] != "node-a" || p.AllowNodes[1] != "node-b" {
		t.Fatalf("节点列表未排序去重: %v", p.AllowNodes)
	}
	if len(p.AllowCIDRs) != 2 || p.AllowCIDRs[0] != "10.0.0.0/8" {
		t.Fatalf("网段未排序去重: %v", p.AllowCIDRs)
	}
	if len(p.AllowPorts) != 2 {
		t.Fatalf("端口区间未去重: %v", p.AllowPorts)
	}
	if p.AllowPorts[0].To != 443 {
		t.Fatalf("单端口应补成 From=To: %v", p.AllowPorts[0])
	}
	if p.AllowPorts[1].From != 8000 || p.AllowPorts[1].To != 8100 {
		t.Fatalf("反向区间应被纠正: %v", p.AllowPorts[1])
	}
}

func TestNormalizeRejectsInvalid(t *testing.T) {
	if _, err := Normalize(proto.MeshPolicy{AllowCIDRs: []string{"192.168.1.1"}}); err == nil {
		t.Fatal("缺少掩码的地址应报错")
	}
	if _, err := Normalize(proto.MeshPolicy{AllowPorts: []proto.PortRange{{From: 0, To: 70000}}}); err == nil {
		t.Fatal("越界端口应报错")
	}
}

func TestStorePersistsAndKeepsAllowLAN(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yaml.mesh.json")
	store, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set("node-a", proto.MeshPolicy{AllowCIDRs: []string{"10.0.0.0/8"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAllowLAN("node-a", true); err != nil {
		t.Fatal(err)
	}

	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.Get("node-a")
	if !got.AllowLAN {
		t.Fatal("局域网开关应持久化")
	}
	if len(got.AllowCIDRs) != 1 || got.AllowCIDRs[0] != "10.0.0.0/8" {
		t.Fatalf("网段应保留: %v", got.AllowCIDRs)
	}

	// 只改 AllowLAN 不应清掉管理员设置的其他字段。
	if err := reloaded.SetAllowLAN("node-a", false); err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Get("node-a"); got.AllowLAN || len(got.AllowCIDRs) != 1 {
		t.Fatalf("关闭局域网开关后其他字段应保留: %+v", got)
	}
}

func TestStoreGetMissingReturnsZero(t *testing.T) {
	store, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if p := store.Get("nobody"); p.AllowLAN || len(p.AllowNodes) != 0 {
		t.Fatalf("不存在的节点应返回零值策略: %+v", p)
	}
}
