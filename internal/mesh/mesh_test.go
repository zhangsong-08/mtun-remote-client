// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package mesh

import (
	"net"
	"testing"

	"mtun/pkg/proto"
)

func newTestKeys(t *testing.T) (KeyPair, KeyPair) {
	t.Helper()
	a, err := LoadOrCreateKey(t.TempDir() + "/a.netkey")
	if err != nil {
		t.Fatalf("生成密钥失败: %v", err)
	}
	b, err := LoadOrCreateKey(t.TempDir() + "/b.netkey")
	if err != nil {
		t.Fatalf("生成密钥失败: %v", err)
	}
	return a, b
}

func TestSharedKeyMatchesOnBothSides(t *testing.T) {
	a, b := newTestKeys(t)
	k1, err := SharedKey(a.Private, b.PublicBase64(), "node-a", "node-b")
	if err != nil {
		t.Fatalf("派生密钥失败: %v", err)
	}
	k2, err := SharedKey(b.Private, a.PublicBase64(), "node-b", "node-a")
	if err != nil {
		t.Fatalf("派生密钥失败: %v", err)
	}
	if k1 != k2 {
		t.Fatal("双方派生出的对称密钥应一致")
	}
	if k1 == [KeySize]byte{} {
		t.Fatal("密钥不应全零")
	}
}

func TestLoadOrCreateKeyIsStable(t *testing.T) {
	path := t.TempDir() + "/node.netkey"
	first, err := LoadOrCreateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadOrCreateKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if first.PublicBase64() != second.PublicBase64() {
		t.Fatal("重复加载应得到同一密钥")
	}
}

func TestSealOpenRoundTrip(t *testing.T) {
	a, b := newTestKeys(t)
	key, err := SharedKey(a.Private, b.PublicBase64(), "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte("ip-packet-bytes")
	nonce, cipherText, err := seal(&key, plain)
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	got, err := open(&key, nonce, cipherText)
	if err != nil {
		t.Fatalf("解密失败: %v", err)
	}
	if string(got) != string(plain) {
		t.Fatalf("解密结果不一致: %q", got)
	}
	// 篡改密文必须失败。
	cipherText[0] ^= 0xff
	if _, err := open(&key, nonce, cipherText); err == nil {
		t.Fatal("密文被篡改时应解密失败")
	}
}

func TestDatagramRoundTrip(t *testing.T) {
	dg := Datagram{Kind: KindData, Src: "node-a", Dst: "node-b", Nonce: make([]byte, nonceSize), Payload: []byte("cipher")}
	raw, err := dg.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseDatagram(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != dg.Kind || got.Src != dg.Src || got.Dst != dg.Dst || string(got.Payload) != "cipher" {
		t.Fatalf("解析结果不符: %+v", got)
	}
}

func TestParseDatagramRejectsBadMagic(t *testing.T) {
	if _, err := ParseDatagram([]byte("XXXX\x01\x01\x00\x00")); err == nil {
		t.Fatal("非法 magic 应报错")
	}
}

// ipv4TCP 构造一个最小 IPv4/TCP 包，用于 ACL 判定。
func ipv4TCP(src, dst string, dstPort int) []byte {
	pkt := make([]byte, 40)
	pkt[0] = 0x45
	pkt[9] = 6 // TCP
	copy(pkt[12:16], net.ParseIP(src).To4())
	copy(pkt[16:20], net.ParseIP(dst).To4())
	pkt[20+2] = byte(dstPort >> 8)
	pkt[20+3] = byte(dstPort)
	return pkt
}

func TestAllowInboundPolicy(t *testing.T) {
	self := net.ParseIP("100.64.0.2")
	pkt := ipv4TCP("100.64.0.3", "100.64.0.2", 8080)

	if !AllowInbound(proto.MeshPolicy{}, self, "node-c", pkt) {
		t.Fatal("默认策略应允许访问本机虚拟 IP")
	}
	// 目标不是本机：本期不转发内网。
	other := ipv4TCP("100.64.0.3", "192.168.1.10", 8080)
	if AllowInbound(proto.MeshPolicy{}, self, "node-c", other) {
		t.Fatal("非本机虚拟 IP 应被拒绝")
	}
	// 来源节点白名单。
	policy := proto.MeshPolicy{AllowNodes: []string{"node-a"}}
	if AllowInbound(policy, self, "node-c", pkt) {
		t.Fatal("不在允许列表的节点应被拒绝")
	}
	if !AllowInbound(policy, self, "node-a", pkt) {
		t.Fatal("允许列表内的节点应放行")
	}
	// 端口白名单。
	policy = proto.MeshPolicy{AllowPorts: []proto.PortRange{{From: 9000, To: 9100}}}
	if AllowInbound(policy, self, "node-a", pkt) {
		t.Fatal("端口不在区间内应被拒绝")
	}
	policy.AllowPorts = []proto.PortRange{{From: 8000, To: 8100}}
	if !AllowInbound(policy, self, "node-a", pkt) {
		t.Fatal("端口在区间内应放行")
	}
	// 目标网段白名单不含本机 IP。
	policy = proto.MeshPolicy{AllowCIDRs: []string{"100.64.0.0/24"}}
	if !AllowInbound(policy, self, "node-a", pkt) {
		t.Fatal("目标落在允许网段内应放行")
	}
	policy.AllowCIDRs = []string{"10.0.0.0/8"}
	if AllowInbound(policy, self, "node-a", pkt) {
		t.Fatal("目标不在允许网段内应被拒绝")
	}
}

func TestDestIPIPv6(t *testing.T) {
	pkt := make([]byte, 40)
	pkt[0] = 0x60
	copy(pkt[24:40], net.ParseIP("fd00::2").To16())
	if got := destIP(pkt); got == nil || got.String() != "fd00::2" {
		t.Fatalf("IPv6 目标解析失败: %v", got)
	}
}
