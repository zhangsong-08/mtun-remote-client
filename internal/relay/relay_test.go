// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package relay

import (
	"context"
	"encoding/binary"
	"log/slog"
	"net"
	"testing"
	"time"

	"mtun/internal/mesh"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(nopWriter{}, &slog.HandlerOptions{Level: slog.LevelError}))
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }

// startRelay 启动中继并等待监听地址就绪。
func startRelay(t *testing.T, token string) (*Relay, string, context.CancelFunc) {
	t.Helper()
	r := New("127.0.0.1:0", token, testLogger())
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = r.Run(ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if addr := r.LocalAddr(); addr != "" {
			return r, addr, cancel
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	t.Fatal("中继未能开始监听")
	return nil, "", nil
}

func registerPacket(t *testing.T, nodeID, token string) []byte {
	t.Helper()
	ts := uint64(time.Now().Unix())
	payload := make([]byte, 8+16)
	binary.BigEndian.PutUint64(payload[:8], ts)
	copy(payload[8:], mesh.RegisterMAC(token, nodeID, ts))
	raw, err := mesh.Datagram{Kind: mesh.KindRegister, Src: nodeID, Payload: payload}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRelayForwardsToRegisteredNode(t *testing.T) {
	const token = "relay-secret"
	_, relayAddr, cancel := startRelay(t, token)
	defer cancel()
	target, err := net.ResolveUDPAddr("udp", relayAddr)
	if err != nil {
		t.Fatal(err)
	}

	clientA, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer clientA.Close()
	clientB, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer clientB.Close()

	if _, err := clientA.WriteToUDP(registerPacket(t, "node-a", token), target); err != nil {
		t.Fatal(err)
	}
	if _, err := clientB.WriteToUDP(registerPacket(t, "node-b", token), target); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)

	body := []byte("cipher-bytes")
	raw, err := mesh.Datagram{Kind: mesh.KindData, Src: "node-a", Dst: "node-b", Nonce: make([]byte, 12), Payload: body}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := clientA.WriteToUDP(raw, target); err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, 1600)
	_ = clientB.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := clientB.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("node-b 未收到转发数据: %v", err)
	}
	got, err := mesh.ParseDatagram(buf[:n])
	if err != nil {
		t.Fatal(err)
	}
	if got.Src != "node-a" || got.Dst != "node-b" || string(got.Payload) != string(body) {
		t.Fatalf("转发内容不符: %+v", got)
	}
}

func TestRelayRejectsForgedRegister(t *testing.T) {
	_, relayAddr, cancel := startRelay(t, "relay-secret")
	defer cancel()
	target, _ := net.ResolveUDPAddr("udp", relayAddr)

	attacker, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer attacker.Close()
	victim, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer victim.Close()

	// 用错误令牌注册他人的节点 ID。
	if _, err := attacker.WriteToUDP(registerPacket(t, "node-b", "wrong-token"), target); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)

	raw, _ := mesh.Datagram{Kind: mesh.KindData, Src: "node-a", Dst: "node-b", Nonce: make([]byte, 12)}.Encode()
	if _, err := victim.WriteToUDP(raw, target); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1600)
	_ = victim.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, _, err := victim.ReadFromUDP(buf); err == nil {
		dg, _ := mesh.ParseDatagram(buf[:n])
		if dg.Kind == mesh.KindData {
			t.Fatal("伪造注册不应让数据被转发到该节点")
		}
	}
}

func TestRelayReportsUnreachable(t *testing.T) {
	const token = "relay-secret"
	_, relayAddr, cancel := startRelay(t, token)
	defer cancel()
	target, _ := net.ResolveUDPAddr("udp", relayAddr)

	client, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.WriteToUDP(registerPacket(t, "node-a", token), target); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)

	raw, _ := mesh.Datagram{Kind: mesh.KindData, Src: "node-a", Dst: "node-missing", Nonce: make([]byte, 12)}.Encode()
	if _, err := client.WriteToUDP(raw, target); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1600)
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := client.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("未收到不可达提示: %v", err)
	}
	dg, err := mesh.ParseDatagram(buf[:n])
	if err != nil {
		t.Fatal(err)
	}
	if dg.Kind != mesh.KindUnreach || string(dg.Payload) != "node-missing" {
		t.Fatalf("不可达提示不符: %+v", dg)
	}
}
