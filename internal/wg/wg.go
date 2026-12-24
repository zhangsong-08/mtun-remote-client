// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package wg

import "log/slog"

type Stats struct {
	ReceiveBytes  uint64
	TransmitBytes uint64
}

// Device 是数据面的抽象边界，后续用 wireguard-go + tun 实现。
type Device interface {
	Up() error
	Close() error
	SetPeerEndpoint(publicKey, endpoint string) error
	Stats() Stats
}

// Noop 是保留的数据面占位：当前组网由 internal/mesh（自研加密 UDP + 中继）实现，
// 这里不接管任何流量。后续若接入 wireguard-go，可替换为真实设备。
type Noop struct {
	log *slog.Logger
}

func NewNoop(log *slog.Logger) *Noop {
	return &Noop{log: log}
}

func (n *Noop) Up() error {
	n.log.Debug("wireguard 数据面未启用：组网由 internal/mesh 提供")
	return nil
}

func (n *Noop) Close() error {
	return nil
}

func (n *Noop) SetPeerEndpoint(publicKey, endpoint string) error {
	n.log.Debug("wireguard endpoint ignored", "peer", publicKey, "endpoint", endpoint)
	return nil
}

func (n *Noop) Stats() Stats {
	return Stats{}
}
