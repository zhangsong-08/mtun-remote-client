// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

// Package relay 是服务端 UDP 中继：客户端先登记自己的 UDP 地址，
// 之后按封包头里的目标节点盲转发，服务端不持有任何解密密钥。
package relay

import (
	"context"
	"crypto/hmac"
	"encoding/binary"
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"

	"mtun/internal/mesh"
)

const (
	// entryTTL 是节点表项的有效期，客户端每 15 秒注册一次。
	entryTTL = 45 * time.Second
	// cleanupInterval 是清理过期表项的周期。
	cleanupInterval = 15 * time.Second
	// registerClockSkew 允许的注册时间戳偏差。
	registerClockSkew = 2 * time.Minute
)

type entry struct {
	addr *net.UDPAddr
	seen time.Time
}

// Relay 是 UDP 中继服务。
type Relay struct {
	addr  string
	token string
	log   *slog.Logger

	mu    sync.Mutex
	peers map[string]*entry

	addrMu sync.Mutex
	local  string
}

// LocalAddr 返回实际监听地址（Run 开始监听后才有值）。
func (r *Relay) LocalAddr() string {
	r.addrMu.Lock()
	defer r.addrMu.Unlock()
	return r.local
}

func New(addr, token string, log *slog.Logger) *Relay {
	return &Relay{addr: addr, token: token, log: log, peers: map[string]*entry{}}
}

// Peers 返回当前登记且未过期的节点数，供面板展示。
func (r *Relay) Peers() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.peers)
}

func (r *Relay) Run(ctx context.Context) error {
	conn, err := net.ListenPacket("udp", r.addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()
	r.log.Info("relay listening", "addr", conn.LocalAddr().String())
	r.addrMu.Lock()
	r.local = conn.LocalAddr().String()
	r.addrMu.Unlock()

	go r.cleanupLoop(ctx)

	buf := make([]byte, mesh.MaxPacket)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		from, ok := addr.(*net.UDPAddr)
		if !ok {
			continue
		}
		r.handle(conn, buf[:n], from)
	}
}

func (r *Relay) handle(conn net.PacketConn, pkt []byte, from *net.UDPAddr) {
	dg, err := mesh.ParseDatagram(pkt)
	if err != nil || dg.Src == "" {
		return
	}
	switch dg.Kind {
	case mesh.KindRegister:
		if !r.verify(dg.Src, dg.Payload) {
			r.log.Debug("中继注册校验失败", "node", dg.Src, "from", from.String())
			return
		}
		r.touch(dg.Src, from)
	case mesh.KindData:
		// 数据包同样刷新来源表项，避免注册包与数据包不同步导致丢包。
		r.touch(dg.Src, from)
		if dg.Dst == "" || dg.Dst == dg.Src {
			return
		}
		target := r.lookup(dg.Dst)
		if target == nil {
			r.replyUnreachable(conn, from, dg.Src, dg.Dst)
			return
		}
		if _, err := conn.WriteTo(pkt, target); err != nil {
			r.log.Debug("中继转发失败", "from", dg.Src, "to", dg.Dst, "err", err)
		}
	}
}

// verify 校验注册包的 HMAC 与时间戳，防止任意主机把节点 ID 指向自己。
func (r *Relay) verify(nodeID string, payload []byte) bool {
	if r.token == "" || len(payload) != 8+16 {
		return false
	}
	ts := int64(binary.BigEndian.Uint64(payload[:8]))
	skew := time.Since(time.Unix(ts, 0))
	if skew > registerClockSkew || skew < -registerClockSkew {
		return false
	}
	want := mesh.RegisterMAC(r.token, nodeID, uint64(ts))
	return hmac.Equal(want, payload[8:])
}

func (r *Relay) touch(nodeID string, addr *net.UDPAddr) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *addr
	r.peers[nodeID] = &entry{addr: &cp, seen: time.Now()}
}

func (r *Relay) lookup(nodeID string) *net.UDPAddr {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.peers[nodeID]
	if !ok || time.Since(e.seen) > entryTTL {
		return nil
	}
	return e.addr
}

// replyUnreachable 告知源节点目标不可达，客户端据此记录日志并丢包。
func (r *Relay) replyUnreachable(conn net.PacketConn, to *net.UDPAddr, src, dst string) {
	dg := mesh.Datagram{Kind: mesh.KindUnreach, Src: src, Payload: []byte(dst)}
	raw, err := dg.Encode()
	if err != nil {
		return
	}
	_, _ = conn.WriteTo(raw, to)
}

func (r *Relay) cleanupLoop(ctx context.Context) {
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.cleanup()
		}
	}
}

func (r *Relay) cleanup() {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	for id, e := range r.peers {
		if now.Sub(e.seen) > entryTTL {
			delete(r.peers, id)
		}
	}
}
