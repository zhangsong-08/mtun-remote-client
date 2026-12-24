// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

//go:build windows

package tun

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

// wintunAPI 是 wintun.dll 导出的函数集合。
// DLL 由 wintun_amd64.go / wintun_arm64.go 内嵌，无需用户单独安装。
type wintunAPI struct {
	openAdapter          *syscall.LazyProc
	createAdapter        *syscall.LazyProc
	closeAdapter         *syscall.LazyProc
	startSession         *syscall.LazyProc
	endSession           *syscall.LazyProc
	getReadWaitEvent     *syscall.LazyProc
	receivePacket        *syscall.LazyProc
	releaseReceivePacket *syscall.LazyProc
	allocateSendPacket   *syscall.LazyProc
	sendPacket           *syscall.LazyProc
}

var (
	wintunOnce sync.Once
	wintunVal  *wintunAPI
	wintunErr  error
)

func wintun() (*wintunAPI, error) {
	wintunOnce.Do(func() { wintunVal, wintunErr = loadWintun() })
	return wintunVal, wintunErr
}

func loadWintun() (*wintunAPI, error) {
	dll, err := loadWintunDLL()
	if err != nil {
		return nil, err
	}
	return &wintunAPI{
		openAdapter:          dll.NewProc("WintunOpenAdapter"),
		createAdapter:        dll.NewProc("WintunCreateAdapter"),
		closeAdapter:         dll.NewProc("WintunCloseAdapter"),
		startSession:         dll.NewProc("WintunStartSession"),
		endSession:           dll.NewProc("WintunEndSession"),
		getReadWaitEvent:     dll.NewProc("WintunGetReadWaitEvent"),
		receivePacket:        dll.NewProc("WintunReceivePacket"),
		releaseReceivePacket: dll.NewProc("WintunReleaseReceivePacket"),
		allocateSendPacket:   dll.NewProc("WintunAllocateSendPacket"),
		sendPacket:           dll.NewProc("WintunSendPacket"),
	}, nil
}

// loadWintunDLL 优先加载程序同目录的 wintun.dll（便于用户替换版本），
// 否则释放内嵌的官方预编译 DLL 到用户缓存目录再加载。
func loadWintunDLL() (*syscall.LazyDLL, error) {
	if exe, err := os.Executable(); err == nil {
		local := filepath.Join(filepath.Dir(exe), "wintun.dll")
		if _, statErr := os.Stat(local); statErr == nil {
			dll := syscall.NewLazyDLL(local)
			if loadErr := dll.Load(); loadErr == nil {
				return dll, nil
			}
		}
	}
	path, err := extractWintun()
	if err != nil {
		return nil, err
	}
	dll := syscall.NewLazyDLL(path)
	if err := dll.Load(); err != nil {
		return nil, fmt.Errorf("加载内置 wintun.dll 失败: %w", err)
	}
	return dll, nil
}

// extractWintun 把内嵌 DLL 释放到 %LOCALAPPDATA%\mtun\wintun\<arch>\ 并返回绝对路径。
// 同尺寸文件已存在时直接复用；同时释放 Wintun 预编译许可文件。
func extractWintun() (string, error) {
	if wintunDLLFile == "" {
		return "", fmt.Errorf("%s 未内置 wintun.dll，请把 wintun.dll 放在程序同目录", runtime.GOARCH)
	}
	data, err := wintunFS.ReadFile(wintunDLLFile)
	if err != nil {
		return "", fmt.Errorf("读取内置 wintun.dll 失败: %w", err)
	}
	dir, err := wintunCacheDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建 wintun 缓存目录失败: %w", err)
	}
	target := filepath.Join(dir, "wintun.dll")
	if info, err := os.Stat(target); err == nil && info.Size() == int64(len(data)) {
		return target, nil
	}
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		// 文件可能正被其他进程使用，退回到已有文件。
		if _, statErr := os.Stat(target); statErr == nil {
			return target, nil
		}
		return "", fmt.Errorf("释放 wintun.dll 失败: %w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		if _, statErr := os.Stat(target); statErr == nil {
			return target, nil
		}
		return "", fmt.Errorf("释放 wintun.dll 失败: %w", err)
	}
	if license, err := wintunFS.ReadFile(wintunLicenseFile); err == nil {
		_ = os.WriteFile(filepath.Join(dir, "WINTUN-LICENSE.txt"), license, 0o644)
	}
	return target, nil
}

func wintunCacheDir() (string, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		if dir, err := os.UserCacheDir(); err == nil {
			base = dir
		}
	}
	if base == "" {
		exe, err := os.Executable()
		if err != nil {
			return "", errors.New("无法确定可写目录，请把 wintun.dll 放在程序同目录")
		}
		base = filepath.Dir(exe)
	}
	return filepath.Join(base, "mtun", "wintun", runtime.GOARCH), nil
}

type device struct {
	api       *wintunAPI
	adapter   uintptr
	session   uintptr
	event     syscall.Handle
	name      string
	created   bool
	writeMu   sync.Mutex
	closeOnce sync.Once
	// mu 保护会话与适配器句柄：Close 与 Read/Write 并发时必须互斥，
	// 否则会在驱动仍收发时释放适配器内存，导致进程崩溃。
	mu     sync.RWMutex
	closed bool
}

func openDevice(cfg Config) (Device, error) {
	api, err := wintun()
	if err != nil {
		return nil, err
	}
	namePtr, err := syscall.UTF16PtrFromString(cfg.Name)
	if err != nil {
		return nil, err
	}

	adapter, _, _ := api.openAdapter.Call(uintptr(unsafe.Pointer(namePtr)))
	created := false
	if adapter == 0 {
		tunnelType, err := syscall.UTF16PtrFromString("mtun")
		if err != nil {
			return nil, err
		}
		var callErr error
		adapter, _, callErr = api.createAdapter.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(unsafe.Pointer(tunnelType)), 0)
		if adapter == 0 {
			return nil, fmt.Errorf("创建 wintun 适配器失败（需要管理员权限）: %v", callErr)
		}
		created = true
	}

	session, _, callErr := api.startSession.Call(adapter, sessionCapacity)
	if session == 0 {
		if created {
			api.closeAdapter.Call(adapter)
		}
		return nil, fmt.Errorf("启动 wintun 会话失败: %v", callErr)
	}
	event, _, _ := api.getReadWaitEvent.Call(session)
	d := &device{api: api, adapter: adapter, session: session, event: syscall.Handle(event), name: cfg.Name, created: created}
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

// bytesAt 把 wintun 返回的裸指针包装成切片。
// 该内存由驱动分配、在 WintunReleaseReceivePacket / WintunSendPacket 之前有效，
// 不参与 Go GC；unsafeptr 检查会对此处 uintptr→Pointer 报警，属已知误报。
func bytesAt(ptr uintptr, n int) []byte {
	return unsafe.Slice((*byte)(unsafe.Pointer(ptr)), n)
}

func (d *device) Name() string { return d.name }

func (d *device) Read(p []byte) (int, error) {
	for {
		var size uint32
		d.mu.RLock()
		if d.closed {
			d.mu.RUnlock()
			return 0, errors.New("虚拟网卡已关闭")
		}
		// 通过 syscall.Syscall 直接调用，满足 vet 对 uintptr→Pointer 的安全约定。
		ptr, _, callErr := syscall.Syscall(d.api.receivePacket.Addr(), 2, d.session, uintptr(unsafe.Pointer(&size)), 0)
		if ptr != 0 {
			n := int(size)
			if n > len(p) {
				n = len(p)
			}
			// wintun 返回的是驱动缓冲区指针（非 Go 内存，release 前有效）。
			buf := bytesAt(ptr, int(size))
			copy(p[:n], buf[:n])
			d.api.releaseReceivePacket.Call(d.session, ptr)
			d.mu.RUnlock()
			return n, nil
		}
		d.mu.RUnlock()
		if callErr != errorNoMoreItems {
			return 0, fmt.Errorf("读取虚拟网卡失败: %v", callErr)
		}
		// 没有待处理的包：等可读事件（最多 1 秒，便于响应关闭）。
		_, _ = syscall.WaitForSingleObject(d.event, 1000)
	}
}

func (d *device) Write(p []byte) (int, error) {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed {
		return 0, errors.New("虚拟网卡已关闭")
	}
	for attempt := 0; attempt < 50; attempt++ {
		ptr, _, callErr := syscall.Syscall(d.api.allocateSendPacket.Addr(), 2, d.session, uintptr(len(p)), 0)
		if ptr != 0 {
			buf := bytesAt(ptr, len(p))
			copy(buf, p)
			d.api.sendPacket.Call(d.session, ptr)
			return len(p), nil
		}
		if callErr == errorNoMoreItems {
			time.Sleep(2 * time.Millisecond)
			continue
		}
		return 0, fmt.Errorf("写入虚拟网卡失败（包长 %d）: %v", len(p), callErr)
	}
	return 0, errors.New("虚拟网卡发送队列已满")
}

func (d *device) Close() error {
	d.closeOnce.Do(func() {
		d.mu.Lock()
		d.closed = true
		session, adapter := d.session, d.adapter
		d.session, d.adapter = 0, 0
		d.mu.Unlock()
		if session != 0 {
			d.api.endSession.Call(session)
		}
		if adapter != 0 {
			d.api.closeAdapter.Call(adapter)
		}
	})
	return nil
}
