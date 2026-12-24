// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

// Package tun 提供跨平台的虚拟网卡（TUN）抽象：Linux 用 /dev/net/tun，
// Windows 用 wintun.dll（需随程序放在同目录并具备管理员权限）。
package tun

import (
	"errors"
	"fmt"
)

// Device 是一块 TUN 虚拟网卡，Read/Write 以单个 IP 包为单位。
type Device interface {
	Name() string
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Close() error
}

// Config 是创建虚拟网卡所需的参数。
type Config struct {
	// Name 是网卡名称，Linux 默认 mtun0，Windows 默认 mtun。
	Name string
	// Address 是本机虚拟 IP（如 100.64.0.2），CIDR 是整段虚拟网段（如 100.64.0.0/10）。
	Address string
	CIDR    string
	MTU     int
}

// ErrUnsupported 表示当前系统或缺少驱动时无法创建虚拟网卡。
var ErrUnsupported = errors.New("当前系统不支持虚拟网卡")

func (c Config) withDefaults() Config {
	if c.Name == "" {
		c.Name = defaultName
	}
	if c.MTU <= 0 || c.MTU > 1400 {
		c.MTU = 1280
	}
	return c
}

// Open 按平台创建并配置虚拟网卡；不可用时返回带原因的错误，调用方降级处理。
func Open(cfg Config) (Device, error) {
	cfg = cfg.withDefaults()
	if cfg.Address == "" || cfg.CIDR == "" {
		return nil, errors.New("缺少虚拟网卡地址或网段")
	}
	dev, err := openDevice(cfg)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	return dev, nil
}
