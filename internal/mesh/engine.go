// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

// Package mesh 实现节点之间的虚拟组网数据面：虚拟网卡 reads/writes IP 包，
// 用节点间 X25519 派生的 AES-256-GCM 密钥加密，经服务端 UDP 中继按目标节点盲转发。
package mesh

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"mtun/internal/tun"
	"mtun/pkg/proto"
)

const (
	// registerInterval 是中继注册与保活间隔，需小于中继侧的表项过期时间。
	registerInterval = 15 * time.Second
	registerMACSize  = 16
)

// Options 是创建组网引擎的参数。
type Options struct {
	NodeID string
	Keys   KeyPair
	// Enabled 由服务端下发决定；未启用时不创建虚拟网卡。
	Enabled bool
	// TunName 为空时使用平台默认网卡名，MTU 默认 1280。
	TunName    string
	MTU        int
	RelayAddr  string
	RelayToken string
	SelfIP     net.IP
	CIDR       *net.IPNet
	Policy     proto.MeshPolicy
	Peers      []proto.NetPeer
	Log        *slog.Logger
}

type peer struct {
	id     string
	ip     net.IP
	key    [KeySize]byte
	online bool
}

// Engine 是单节点的组网数据面。
type Engine struct {
	nodeID     string
	keys       KeyPair
	log        *slog.Logger
	relayToken string
	tunName    string
	mtu        int
	enabled    bool

	devMu  sync.Mutex
	dev    tun.Device
	devErr error

	udp *net.UDPConn

	relayMu   sync.Mutex
	relayName string
	relayAddr *net.UDPAddr

	mu     sync.RWMutex
	selfIP net.IP
	cidr   *net.IPNet
	policy proto.MeshPolicy
	peers  map[string]*peer
	byIP   map[string]string

	writeMu sync.Mutex

	txPackets atomic.Uint64
	txBytes   atomic.Uint64
	rxPackets atomic.Uint64
	rxBytes   atomic.Uint64
	dropped   atomic.Uint64
	lastReg   atomic.Int64
}

// New 创建引擎。虚拟网卡不可用时仍返回引擎（DeviceErr 记录原因），便于面板展示降级状态。
func New(opt Options) (*Engine, error) {
	if opt.NodeID == "" {
		return nil, errors.New("缺少节点 ID")
	}
	log := opt.Log
	if log == nil {
		log = slog.Default()
	}
	udp, err := net.ListenUDP("udp", &net.UDPAddr{})
	if err != nil {
		return nil, fmt.Errorf("打开组网 UDP 端口失败: %w", err)
	}
	e := &Engine{
		nodeID:     opt.NodeID,
		keys:       opt.Keys,
		log:        log,
		relayToken: opt.RelayToken,
		tunName:    opt.TunName,
		mtu:        opt.MTU,
		enabled:    opt.Enabled,
		udp:        udp,
		peers:      map[string]*peer{},
		byIP:       map[string]string{},
	}
	if e.mtu <= 0 {
		e.mtu = 1280
	}
	e.mu.Lock()
	e.selfIP = opt.SelfIP
	e.cidr = opt.CIDR
	e.policy = opt.Policy
	e.rebuildLocked(opt.Peers)
	e.mu.Unlock()
	e.setRelay(opt.RelayAddr)
	return e, nil
}

// Ready 表示虚拟网卡是否可用。
func (e *Engine) Ready() bool { return e.device() != nil }

// PubKey 返回本机组网公钥（base64），用于注册消息。
func (e *Engine) PubKey() string { return e.keys.PublicBase64() }

// SetNetConfig 应用服务端下发的组网配置：虚拟 IP、网段、对端列表与访问策略。
func (e *Engine) SetNetConfig(cfg proto.NetConfig) {
	e.mu.Lock()
	if ip := net.ParseIP(cfg.SelfIP); ip != nil {
		e.selfIP = ip
	}
	if _, cidr, err := net.ParseCIDR(cfg.CIDR); err == nil {
		e.cidr = cidr
	}
	e.policy = cfg.Policy
	e.rebuildLocked(cfg.Peers)
	e.mu.Unlock()

	if cfg.RelayToken != "" {
		e.relayToken = cfg.RelayToken
	}
	if cfg.RelayAddr != "" {
		e.setRelay(cfg.RelayAddr)
	}
	if cfg.MTU > 0 {
		e.mtu = cfg.MTU
	}
	e.mu.Lock()
	e.enabled = cfg.Enabled
	e.mu.Unlock()
}

// rebuildLocked 重建对端路由表，并预计算每对节点的对称密钥。调用方需持有 e.mu。
func (e *Engine) rebuildLocked(peers []proto.NetPeer) {
	next := make(map[string]*peer, len(peers))
	byIP := make(map[string]string, len(peers))
	for _, n := range peers {
		if n.NodeID == "" || n.NodeID == e.nodeID || n.NodePubKey == "" {
			continue
		}
		ip := net.ParseIP(n.OverlayIP)
		if ip == nil {
			continue
		}
		key, err := SharedKey(e.keys.Private, n.NodePubKey, e.nodeID, n.NodeID)
		if err != nil {
			e.log.Warn("跳过无法派生出密钥的对端节点", "node", n.NodeID, "err", err)
			continue
		}
		next[n.NodeID] = &peer{id: n.NodeID, ip: ip, key: key, online: n.Online}
		byIP[ip.String()] = n.NodeID
	}
	e.peers = next
	e.byIP = byIP
}

func (e *Engine) setRelay(addr string) {
	e.relayMu.Lock()
	defer e.relayMu.Unlock()
	e.relayName = addr
	e.relayAddr = nil
	if addr == "" {
		return
	}
	if resolved, err := net.ResolveUDPAddr("udp", addr); err == nil {
		e.relayAddr = resolved
	}
}

// resolveRelay 在首次解析失败（如 DNS 未就绪）时重试。
func (e *Engine) resolveRelay() *net.UDPAddr {
	e.relayMu.Lock()
	defer e.relayMu.Unlock()
	if e.relayAddr == nil && e.relayName != "" {
		if resolved, err := net.ResolveUDPAddr("udp", e.relayName); err == nil {
			e.relayAddr = resolved
		}
	}
	return e.relayAddr
}

// Run 启动数据面：等待服务端下发配置、创建虚拟网卡，然后阻塞直到 ctx 取消。
// 网卡创建失败不会退出进程，只在状态里标记不可用（端口转发不受影响）。
func (e *Engine) Run(ctx context.Context) error {
	go e.relayLoop(ctx)
	go e.registerLoop(ctx)
	go e.deviceLoop(ctx)
	<-ctx.Done()
	return nil
}

// deviceLoop 跟随组网开关维护虚拟网卡：启用且拿到虚拟地址时创建，
// 服务端关闭组网或本机停用时立即释放，重新启用后再建。
func (e *Engine) deviceLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			e.closeDevice()
			return
		case <-ticker.C:
		}
		if !e.isEnabled() {
			if e.closeDevice() {
				e.log.Info("组网已关闭，已释放虚拟网卡")
			}
			continue
		}
		if e.device() != nil {
			continue
		}
		if !e.ensureDevice() {
			// 缺驱动/权限时降低重试频率，避免每秒反复加载驱动。
			time.Sleep(4 * time.Second)
			continue
		}
		go e.tunLoop(ctx)
	}
}

// closeDevice 释放虚拟网卡；返回是否真的关闭了设备。
func (e *Engine) closeDevice() bool {
	e.devMu.Lock()
	dev := e.dev
	e.dev = nil
	e.devErr = nil
	e.devMu.Unlock()
	if dev == nil {
		return false
	}
	_ = dev.Close()
	return true
}

// ensureDevice 在服务端已启用组网且拿得到虚拟地址时创建 TUN 设备。
func (e *Engine) ensureDevice() bool {
	e.mu.RLock()
	enabled := e.enabled
	self := e.selfIP
	cidr := e.cidr
	e.mu.RUnlock()
	if !enabled || self == nil || cidr == nil {
		return false
	}
	dev, err := tun.Open(tun.Config{
		Name:    e.tunName,
		Address: self.String(),
		CIDR:    cidr.String(),
		MTU:     e.mtu,
	})
	e.devMu.Lock()
	defer e.devMu.Unlock()
	if err != nil {
		if e.devErr == nil || e.devErr.Error() != err.Error() {
			e.log.Warn("虚拟网卡不可用，组网降级（端口转发不受影响）", "err", err)
		}
		e.devErr = err
		return false
	}
	e.dev = dev
	e.devErr = nil
	e.log.Info("虚拟网卡已就绪", "device", dev.Name(), "ip", self.String(), "cidr", cidr.String())
	return true
}

func (e *Engine) device() tun.Device {
	e.devMu.Lock()
	defer e.devMu.Unlock()
	return e.dev
}

func (e *Engine) isEnabled() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.enabled
}

// Close 释放 UDP 端口与虚拟网卡。
func (e *Engine) Close() error {
	var err error
	if dev := e.device(); dev != nil {
		err = dev.Close()
	}
	if e.udp != nil {
		_ = e.udp.Close()
	}
	return err
}

func (e *Engine) tunLoop(ctx context.Context) {
	dev := e.device()
	if dev == nil {
		return
	}
	buf := make([]byte, MaxPacket)
	for {
		n, err := dev.Read(buf)
		if err != nil {
			if ctx.Err() == nil {
				e.log.Warn("虚拟网卡读取结束", "err", err)
			}
			return
		}
		if n <= 0 {
			continue
		}
		e.handleOutbound(buf[:n])
	}
}

func (e *Engine) relayLoop(ctx context.Context) {
	buf := make([]byte, MaxPacket)
	for {
		n, _, err := e.udp.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() == nil {
				e.log.Debug("组网 UDP 读取结束", "err", err)
			}
			return
		}
		dg, err := ParseDatagram(buf[:n])
		if err != nil {
			continue
		}
		switch dg.Kind {
		case KindData:
			e.handleInbound(dg)
		case KindUnreach:
			e.dropped.Add(1)
			e.log.Warn("虚拟地址不可达：目标节点可能离线", "dst", string(dg.Payload))
		}
	}
}

// handleOutbound 处理虚拟网卡发出的 IP 包：查目标节点 → 加密 → 交给中继。
func (e *Engine) handleOutbound(pkt []byte) {
	dst := destIP(pkt)
	if dst == nil {
		e.dropped.Add(1)
		return
	}
	e.mu.RLock()
	cidr := e.cidr
	self := e.selfIP
	nodeID := ""
	if e.byIP != nil {
		nodeID = e.byIP[dst.String()]
	}
	p := e.peers[nodeID]
	e.mu.RUnlock()

	if cidr == nil || !cidr.Contains(dst) {
		// 目标不在虚拟网段：本期不转发内网设备（AllowLAN 仅配置接口）。
		e.dropped.Add(1)
		return
	}
	if self != nil && dst.Equal(self) {
		e.dropped.Add(1)
		return
	}
	if nodeID == "" || p == nil {
		e.dropped.Add(1)
		e.log.Debug("没有到该虚拟地址的路由", "dst", dst.String())
		return
	}
	nonce, cipherText, err := seal(&p.key, pkt)
	if err != nil {
		e.dropped.Add(1)
		e.log.Warn("加密 IP 包失败", "err", err)
		return
	}
	dg := Datagram{Kind: KindData, Src: e.nodeID, Dst: nodeID, Nonce: nonce, Payload: cipherText}
	raw, err := dg.Encode()
	if err != nil {
		e.dropped.Add(1)
		return
	}
	if err := e.sendRelay(raw); err != nil {
		e.dropped.Add(1)
	}
}

// handleInbound 解密并校验对端 IP 包，通过后写入本机虚拟网卡。
func (e *Engine) handleInbound(dg Datagram) {
	if dg.Dst != "" && dg.Dst != e.nodeID {
		e.dropped.Add(1)
		return
	}
	e.mu.RLock()
	p := e.peers[dg.Src]
	policy := e.policy
	self := e.selfIP
	e.mu.RUnlock()
	if p == nil {
		e.dropped.Add(1)
		e.log.Debug("收到未知节点的组网数据", "src", dg.Src)
		return
	}
	plain, err := open(&p.key, dg.Nonce, dg.Payload)
	if err != nil {
		e.dropped.Add(1)
		e.log.Warn("组网数据解密失败", "src", dg.Src, "err", err)
		return
	}
	if !AllowInbound(policy, self, dg.Src, plain) {
		e.dropped.Add(1)
		e.log.Debug("组网访问被策略拒绝", "src", dg.Src)
		return
	}
	e.writeMu.Lock()
	dev := e.device()
	if dev == nil {
		e.writeMu.Unlock()
		e.dropped.Add(1)
		return
	}
	_, err = dev.Write(plain)
	e.writeMu.Unlock()
	if err != nil {
		e.dropped.Add(1)
		e.log.Warn("写入虚拟网卡失败", "err", err)
		return
	}
	e.rxPackets.Add(1)
	e.rxBytes.Add(uint64(len(plain)))
}

func (e *Engine) sendRelay(b []byte) error {
	addr := e.resolveRelay()
	if addr == nil {
		return errors.New("中继地址尚未解析")
	}
	if _, err := e.udp.WriteToUDP(b, addr); err != nil {
		return err
	}
	e.txPackets.Add(1)
	e.txBytes.Add(uint64(len(b)))
	return nil
}

// registerLoop 周期性向中继登记本节点的 UDP 地址，并顺带保活 NAT 映射。
func (e *Engine) registerLoop(ctx context.Context) {
	e.register()
	ticker := time.NewTicker(registerInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.register()
		}
	}
}

func (e *Engine) register() {
	if e.relayToken == "" {
		return
	}
	if !e.isEnabled() {
		return
	}
	if e.resolveRelay() == nil {
		return
	}
	ts := uint64(time.Now().Unix())
	payload := make([]byte, 8+registerMACSize)
	binary.BigEndian.PutUint64(payload[:8], ts)
	copy(payload[8:], RegisterMAC(e.relayToken, e.nodeID, ts))
	dg := Datagram{Kind: KindRegister, Src: e.nodeID, Payload: payload}
	raw, err := dg.Encode()
	if err != nil {
		return
	}
	if err := e.sendRelay(raw); err == nil {
		e.lastReg.Store(time.Now().Unix())
	}
}

// RegisterMAC 计算中继注册包的校验码，服务端与客户端算法必须一致。
func RegisterMAC(token, nodeID string, ts uint64) []byte {
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write([]byte(nodeID))
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], ts)
	_, _ = mac.Write(buf[:])
	return mac.Sum(nil)[:registerMACSize]
}

// PeerStatus 是面板展示用的对端信息。
type PeerStatus struct {
	NodeID    string `json:"node_id"`
	OverlayIP string `json:"overlay_ip"`
	Online    bool   `json:"online"`
}

// Status 是组网运行状态快照。
type Status struct {
	// Enabled 是服务端下发的组网开关（关闭时客户端不应保留虚拟网卡）。
	Enabled      bool         `json:"enabled"`
	Ready        bool         `json:"ready"`
	Error        string       `json:"error,omitempty"`
	Device       string       `json:"device,omitempty"`
	SelfIP       string       `json:"self_ip,omitempty"`
	CIDR         string       `json:"cidr,omitempty"`
	Relay        string       `json:"relay,omitempty"`
	LastRegister int64        `json:"last_register,omitempty"`
	TxPackets    uint64       `json:"tx_packets"`
	TxBytes      uint64       `json:"tx_bytes"`
	RxPackets    uint64       `json:"rx_packets"`
	RxBytes      uint64       `json:"rx_bytes"`
	Dropped      uint64       `json:"dropped"`
	Peers        []PeerStatus `json:"peers"`
}

// Status 返回当前组网状态。
func (e *Engine) Status() Status {
	dev := e.device()
	st := Status{
		Enabled:      e.isEnabled(),
		Ready:        dev != nil,
		Relay:        e.relayName,
		LastRegister: e.lastReg.Load(),
		TxPackets:    e.txPackets.Load(),
		TxBytes:      e.txBytes.Load(),
		RxPackets:    e.rxPackets.Load(),
		RxBytes:      e.rxBytes.Load(),
		Dropped:      e.dropped.Load(),
	}
	if dev != nil {
		st.Device = dev.Name()
	}
	e.devMu.Lock()
	if !st.Ready && e.devErr != nil {
		st.Error = e.devErr.Error()
	}
	e.devMu.Unlock()
	e.mu.RLock()
	if e.selfIP != nil {
		st.SelfIP = e.selfIP.String()
	}
	if e.cidr != nil {
		st.CIDR = e.cidr.String()
	}
	for _, p := range e.peers {
		st.Peers = append(st.Peers, PeerStatus{NodeID: p.id, OverlayIP: p.ip.String(), Online: p.online})
	}
	e.mu.RUnlock()
	return st
}
