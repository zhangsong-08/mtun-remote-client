// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package backup

import (
	"os"
	"path/filepath"
	"testing"

	"mtun/internal/config"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写入 %s: %v", path, err)
	}
}

func TestExportRestoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "server.yaml")
	writeFile(t, cfgPath, "role: server\ncontrol: \":10000\"\n")
	writeFile(t, cfgPath+".join", "seed\n")
	writeFile(t, cfgPath+".traffic.json", "{\"version\":1}\n")

	ar, err := Export(cfgPath, config.RoleServer)
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	if ar.FileCount() != 3 {
		t.Fatalf("期望 3 个文件，实际 %d: %v", ar.FileCount(), ar.Names())
	}
	if ar.Role != string(config.RoleServer) {
		t.Fatalf("角色应为 server，实际 %q", ar.Role)
	}

	data, err := Encode(ar)
	if err != nil {
		t.Fatalf("编码失败: %v", err)
	}
	decoded, err := Decode(data)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if decoded.FileCount() != 3 {
		t.Fatalf("解析后文件数量不符: %v", decoded.Names())
	}

	// 覆盖目标文件后再恢复，确认内容被写回。
	writeFile(t, cfgPath, "role: server\ncontrol: \":9999\"\n")
	names, err := Restore(cfgPath, config.RoleServer, decoded)
	if err != nil {
		t.Fatalf("恢复失败: %v", err)
	}
	if len(names) != 3 {
		t.Fatalf("期望恢复 3 个文件，实际 %v", names)
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("读取恢复后的配置: %v", err)
	}
	if string(got) != "role: server\ncontrol: \":10000\"\n" {
		t.Fatalf("配置内容未恢复: %q", got)
	}
	if _, err := os.Stat(cfgPath + ".join"); err != nil {
		t.Fatalf("附属文件未恢复: %v", err)
	}
}

func TestRestoreRejectsRoleMismatch(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "client.yaml")
	writeFile(t, cfgPath, "role: client\n")
	ar, err := Export(cfgPath, config.RoleClient)
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	if _, err := Restore(cfgPath, config.RoleServer, ar); err == nil {
		t.Fatal("角色不一致时应拒绝恢复")
	}
}

func TestRestoreRejectsUnknownFile(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "server.yaml")
	writeFile(t, cfgPath, "role: server\n")
	ar := &Archive{
		Version: FormatVersion,
		Role:    string(config.RoleServer),
		Files: map[string][]byte{
			"server.yaml": []byte("role: server\n"),
			"../evil":     []byte("x"),
		},
	}
	if _, err := Restore(cfgPath, config.RoleServer, ar); err == nil {
		t.Fatal("包含白名单外文件时应拒绝恢复")
	}
}

func TestDecodeRejectsBadVersion(t *testing.T) {
	if _, err := Decode([]byte(`{"version":99,"role":"server","files":{"a":"YQ=="}}`)); err == nil {
		t.Fatal("不支持的版本应报错")
	}
}
