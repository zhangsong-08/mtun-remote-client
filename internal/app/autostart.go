// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"mtun/internal/autostart"
)

// noAutostartEnv 显式禁用自动注册自启动（供 E2E / 冒烟测试等临时运行使用）。
const noAutostartEnv = "MTUN_NO_AUTOSTART"

// osExecutable 抽出来便于测试时替换（go test 的测试二进制位于临时目录）。
var osExecutable = os.Executable

// ensureAutostart 在服务端或客户端启动后异步检查并（若未配置）自动注册自启动。
// 整个过程 best-effort：任何错误都只打 Warn 日志，绝不阻塞主流程。
// 已存在的自启动条目保持原样，不强制覆盖。
func ensureAutostart(role, cfgPath string, log *slog.Logger) {
	if skip, reason := shouldSkipAutoRegister(cfgPath); skip {
		log.Info("跳过自动注册自启动", "role", role, "reason", reason)
		return
	}
	m, err := autostart.New(role, cfgPath)
	if err != nil {
		log.Warn("自动注册自启动：初始化失败", "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	st, err := m.Status(ctx)
	if err != nil {
		log.Warn("自动注册自启动：查询状态失败", "err", err)
		return
	}
	if !st.Supported {
		return // 当前平台不支持，静默跳过
	}
	if st.Enabled {
		return // 已启用，跳过
	}
	log.Info("检测到未配置自启动，正在自动注册", "role", role, "mode", st.Mode)
	if _, err := m.Set(ctx, true); err != nil {
		log.Warn("自动注册自启动失败", "role", role, "err", err)
		return
	}
	// 注册后立即启动（计划任务 / NSSM 服务）。
	if err := m.Start(ctx); err != nil {
		log.Warn("自启动已注册但立即启动失败（重启后仍会生效）", "role", role, "err", err)
		return
	}
	log.Info("自启动已注册并启动", "role", role)
}

// shouldSkipAutoRegister 判断是否应跳过*自动*注册自启动，仅作用于 ensureAutostart
// 的隐式注册；显式 CLI `__autostart enable` 不受影响，仍会照用户意图执行。
//
// 跳过条件（满足其一即跳过）：
//  1. 环境变量 MTUN_NO_AUTOSTART 为真值（1/true/yes/on，忽略大小写）；
//  2. 可执行文件位于系统临时目录下（路径易失，重启/清理后自启动即失效）；
//  3. 配置文件位于系统临时目录下（同上）。
func shouldSkipAutoRegister(cfgPath string) (bool, string) {
	if v := os.Getenv(noAutostartEnv); v != "" && truthyEnv(v) {
		return true, "环境变量 " + noAutostartEnv + "=" + v
	}
	if exe, err := osExecutable(); err == nil && isUnderTempDir(exe) {
		return true, "可执行文件位于系统临时目录: " + exe
	}
	if isUnderTempDir(cfgPath) {
		return true, "配置文件位于系统临时目录: " + cfgPath
	}
	return false, ""
}

func truthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// isUnderTempDir 判断路径是否位于系统临时目录 os.TempDir() 之下。
// 仅做路径判断，不要求文件实际存在。
func isUnderTempDir(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	tmp, err := filepath.Abs(os.TempDir())
	if err != nil {
		return false
	}
	// Windows 路径大小写不敏感，统一小写后再比较。
	if runtime.GOOS == "windows" {
		abs = strings.ToLower(abs)
		tmp = strings.ToLower(tmp)
	}
	rel, err := filepath.Rel(tmp, abs)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
