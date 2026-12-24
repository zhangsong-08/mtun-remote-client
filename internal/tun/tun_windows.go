// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

//go:build windows

package tun

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const defaultName = "mtun"

// sessionCapacity 是 wintun 环形缓冲区大小（4 MiB）。
const sessionCapacity = 0x400000

const errorNoMoreItems = syscall.Errno(259)

var (
	wintunDLL = syscall.NewLazyDLL("wintun.dll")

	procOpenAdapter          = wintunDLL.NewProc("WintunOpenAdapter")
	procCreateAdapter        = wintunDLL.NewProc("WintunCreateAdapter")
	procCloseAdapter         = wintunDLL.NewProc("WintunCloseAdapter")
	procStartSession         = wintunDLL.NewProc("WintunStartSession")
	procEndSession           = wintunDLL.NewProc("WintunEndSession")
	procGetReadWaitEvent     = wintunDLL.NewProc("WintunGetReadWaitEvent")
	procReceivePacket        = wintunDLL.NewProc("WintunReceivePacket")
	procReleaseReceivePacket = wintunDLL.NewProc("WintunReleaseReceivePacket")
	procAllocateSendPacket   = wintunDLL.NewProc("WintunAllocateSendPacket")
	procSendPacket           = wintunDLL.NewProc("WintunSendPacket")
)

type device struct {
	adapter   uintptr
	session   uintptr
	event     syscall.Handle
	name      string
	created   bool
	writeMu   sync.Mutex
	closeOnce sync.Once
}

func openDevice(cfg Config) (Device, error) {
	if err := wintunDLL.Load(); err != nil {
		return nil, fmt.Errorf("缺少 wintun.dll，请将其放在程序同目录: %w", err)
	}
	namePtr, err := syscall.UTF16PtrFromString(cfg.Name)
	if err != nil {
		return nil, err
	}

	adapter, _, _ := procOpenAdapter.Call(uintptr(unsafe.Pointer(namePtr)))
	created := false
	if adapter == 0 {
		tunnelType, err := syscall.UTF16PtrFromString("mtun")
		if err != nil {
			return nil, err
		}
		var callErr error
		adapter, _, callErr = procCreateAdapter.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(unsafe.Pointer(tunnelType)), 0)
		if adapter == 0 {
			return nil, fmt.Errorf("创建 wintun 适配器失败（需要管理员权限）: %v", callErr)
		}
		created = true
	}

	session, _, callErr := procStartSession.Call(adapter, sessionCapacity)
	if session == 0 {
		if created {
			procCloseAdapter.Call(adapter)
		}
		return nil, fmt.Errorf("启动 wintun 会话失败: %v", callErr)
	}
	event, _, _ := procGetReadWaitEvent.Call(session)
	d := &device{adapter: adapter, session: session, event: syscall.Handle(event), name: cfg.Name, created: created}
	if err := d.configure(cfg); err != nil {
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

// configure 用 netsh 配置虚拟地址、MTU 与网段路由（需要管理员权限）。
func (d *device) configure(cfg Config) error {
	steps := [][]string{
		{"interface", "ipv4", "set", "address", "name=" + d.name, "source=static",
			"address=" + cfg.Address, "mask=255.255.255.255", "gateway=none"},
		{"interface", "ipv4", "set", "subinterface", d.name, "mtu=" + strconv.Itoa(cfg.MTU), "store=persistent"},
	}
	for _, args := range steps {
		if out, err := exec.Command("netsh", args...).CombinedOutput(); err != nil {
			return fmt.Errorf("配置虚拟网卡失败（netsh %v）: %v %s", args, err, string(out))
		}
	}
	// 路由可能已存在（上次异常退出），失败不影响使用。
	_, _ = exec.Command("netsh", "interface", "ipv4", "add", "route",
		"prefix="+cfg.CIDR, "interface="+d.name, "metric=1").CombinedOutput()
	return nil
}

func (d *device) Name() string { return d.name }

func (d *device) Read(p []byte) (int, error) {
	for {
		var size uint32
		ptr, _, callErr := procReceivePacket.Call(d.session, uintptr(unsafe.Pointer(&size)))
		if ptr != 0 {
			n := int(size)
			if n > len(p) {
				n = len(p)
			}
			copy(p[:n], unsafe.Slice((*byte)(unsafe.Pointer(ptr)), int(size))[:n])
			procReleaseReceivePacket.Call(d.session, ptr)
			return n, nil
		}
		if errno, ok := callErr.(syscall.Errno); !ok || errno != errorNoMoreItems {
			return 0, fmt.Errorf("读取虚拟网卡失败: %v", callErr)
		}
		// 没有待处理的包：等可读事件（最多 1 秒，便于响应关闭）。
		_, _ = syscall.WaitForSingleObject(d.event, 1000)
	}
}

func (d *device) Write(p []byte) (int, error) {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	for attempt := 0; attempt < 50; attempt++ {
		ptr, _, callErr := procAllocateSendPacket.Call(d.session, uintptr(len(p)))
		if ptr != 0 {
			copy(unsafe.Slice((*byte)(unsafe.Pointer(ptr)), len(p)), p)
			procSendPacket.Call(d.session, ptr)
			return len(p), nil
		}
		if errno, ok := callErr.(syscall.Errno); ok && errno == errorNoMoreItems {
			time.Sleep(2 * time.Millisecond)
			continue
		}
		return 0, fmt.Errorf("写入虚拟网卡失败（包长 %d）: %v", len(p), callErr)
	}
	return 0, errors.New("虚拟网卡发送队列已满")
}

func (d *device) Close() error {
	d.closeOnce.Do(func() {
		if d.session != 0 {
			procEndSession.Call(d.session)
			d.session = 0
		}
		if d.adapter != 0 {
			procCloseAdapter.Call(d.adapter)
			d.adapter = 0
		}
	})
	return nil
}
