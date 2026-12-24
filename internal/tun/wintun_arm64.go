// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

//go:build windows && arm64

package tun

import "embed"

// 内嵌 Wintun 官方预编译 DLL（来自 wintun.net 0.14.1，Prebuilt Binaries License）。
//
//go:embed embedded/wintun_arm64.dll embedded/WINTUN-LICENSE.txt
var wintunFS embed.FS

const wintunDLLFile = "embedded/wintun_arm64.dll"

const wintunLicenseFile = "embedded/WINTUN-LICENSE.txt"
