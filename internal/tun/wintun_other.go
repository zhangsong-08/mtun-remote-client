// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

//go:build windows && !amd64 && !arm64

package tun

import "embed"

// 其他 Windows 架构未内置 DLL，需要用户把 wintun.dll 放在程序同目录。
//
//go:embed embedded/WINTUN-LICENSE.txt
var wintunFS embed.FS

const wintunDLLFile = ""

const wintunLicenseFile = "embedded/WINTUN-LICENSE.txt"
