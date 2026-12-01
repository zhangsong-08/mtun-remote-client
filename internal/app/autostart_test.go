// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestTruthyEnv(t *testing.T) {
	cases := map[string]bool{
		"1": true, "true": true, "TRUE": true, "True": true,
		"yes": true, "on": true, "  ON  ": true,
		"0": false, "false": false, "no": false, "off": false,
		"": false, "maybe": false, "2": false,
	}
	for in, want := range cases {
		if got := truthyEnv(in); got != want {
			t.Errorf("truthyEnv(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestIsUnderTempDir(t *testing.T) {
	tmp := os.TempDir()

	if !isUnderTempDir(tmp) {
		t.Errorf("temp dir itself should be considered under temp: %q", tmp)
	}
	sub := filepath.Join(tmp, "mtun-test", "nested", "client.yaml")
	if !isUnderTempDir(sub) {
		t.Errorf("expected %q under temp %q", sub, tmp)
	}
	if isUnderTempDir("") {
		t.Errorf("empty path should not be under temp")
	}

	outside := outsideTempPath(t)
	if isUnderTempDir(outside) {
		t.Errorf("expected %q NOT under temp %q", outside, tmp)
	}
}

// outsideTempPath 返回一个确定不在系统临时目录下的路径（仅用于路径比较，不要求存在）。
func outsideTempPath(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return `C:\Program Files\mtun\configs\client.yaml`
	}
	return `/etc/mtun/client.yaml`
}

// withNonTempExecutable 把 osExecutable 替换为一个非临时目录路径，避免 go test
// 自身的测试二进制位于临时目录而干扰断言。返回恢复函数。
func withNonTempExecutable(t *testing.T) {
	t.Helper()
	orig := osExecutable
	var exe string
	if runtime.GOOS == "windows" {
		exe = `C:\Program Files\mtun\bin\mtun.exe`
	} else {
		exe = `/usr/local/bin/mtun`
	}
	osExecutable = func() (string, error) { return exe, nil }
	t.Cleanup(func() { osExecutable = orig })
}

func TestShouldSkipAutoRegister_EnvForcesSkip(t *testing.T) {
	t.Setenv(noAutostartEnv, "1")
	withNonTempExecutable(t)
	skip, reason := shouldSkipAutoRegister(outsideTempPath(t))
	if !skip {
		t.Fatalf("expected skip when %s is set, reason=%q", noAutostartEnv, reason)
	}
	if reason == "" {
		t.Errorf("expected non-empty reason")
	}
}

func TestShouldSkipAutoRegister_TempConfigSkips(t *testing.T) {
	t.Setenv(noAutostartEnv, "")
	withNonTempExecutable(t)
	cfg := filepath.Join(os.TempDir(), "mtun-skip", "client.yaml")
	skip, reason := shouldSkipAutoRegister(cfg)
	if !skip {
		t.Fatalf("expected skip for temp config %q, reason=%q", cfg, reason)
	}
}

func TestShouldSkipAutoRegister_TempExecutableSkips(t *testing.T) {
	t.Setenv(noAutostartEnv, "")
	// osExecutable 默认在 go test 下本就位于临时目录，无需替换。
	skip, reason := shouldSkipAutoRegister(outsideTempPath(t))
	if !skip {
		t.Fatalf("expected skip when executable is under temp, reason=%q", reason)
	}
}

func TestShouldSkipAutoRegister_NormalPathsNoSkip(t *testing.T) {
	t.Setenv(noAutostartEnv, "")
	withNonTempExecutable(t)
	skip, reason := shouldSkipAutoRegister(outsideTempPath(t))
	if skip {
		t.Fatalf("expected no skip for normal paths, got reason=%q", reason)
	}
}
