// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

//go:build linux

package tun

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const defaultName = "mtun0"

const (
	ifNameSize  = 16
	tunSetIFF   = 0x400454ca
	iffTun      = 0x0001
	iffNoPI     = 0x1000
	ioctlBuffer = 40
)

// ifreq 与 Linux 的 struct ifreq 布局一致（x86_64/arm64 均为 40 字节）。
type ifreq struct {
	Name  [ifNameSize]byte
	Flags uint16
	_     [ioctlBuffer - ifNameSize - 2]byte
}

type device struct {
	file      *os.File
	name      string
	closeOnce sync.Once
}

func openDevice(cfg Config) (Device, error) {
	fd, err := syscall.Open("/dev/net/tun", syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("打开 /dev/net/tun 失败（需要 root 或 CAP_NET_ADMIN）: %w", err)
	}
	var req ifreq
	copy(req.Name[:ifNameSize-1], cfg.Name)
	req.Flags = iffTun | iffNoPI
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(tunSetIFF), uintptr(unsafe.Pointer(&req))); errno != 0 {
		_ = syscall.Close(fd)
		return nil, fmt.Errorf("创建虚拟网卡失败: %v", errno)
	}
	name := strings.TrimRight(string(req.Name[:]), "\x00")
	d := &device{file: os.NewFile(uintptr(fd), "/dev/net/tun"), name: name}
	if err := d.configure(cfg); err != nil {
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

// configure 用 ip 命令配置地址、MTU、启用网卡并添加虚拟网段路由。
func (d *device) configure(cfg Config) error {
	steps := [][]string{
		{"addr", "add", cfg.Address + "/32", "dev", d.name},
		{"link", "set", "dev", d.name, "mtu", strconv.Itoa(cfg.MTU)},
		{"link", "set", "dev", d.name, "up"},
		{"route", "add", cfg.CIDR, "dev", d.name},
	}
	for _, args := range steps {
		cmd := exec.Command("ip", args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("配置虚拟网卡失败（ip %s）: %v %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func (d *device) Name() string { return d.name }

func (d *device) Read(p []byte) (int, error) { return d.file.Read(p) }

func (d *device) Write(p []byte) (int, error) { return d.file.Write(p) }

// Close 关闭 fd 即可；非持久化 TUN 设备会随进程关闭自动消失。
func (d *device) Close() error {
	var err error
	d.closeOnce.Do(func() { err = d.file.Close() })
	return err
}
