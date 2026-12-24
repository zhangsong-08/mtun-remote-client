// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

//go:build !linux && !windows

package tun

import (
	"fmt"
	"runtime"
)

const defaultName = "mtun0"

func openDevice(Config) (Device, error) {
	return nil, fmt.Errorf("%s 尚未实现虚拟网卡支持", runtime.GOOS)
}
