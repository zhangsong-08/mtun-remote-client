// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mtun/internal/backup"
	"mtun/internal/config"
	"mtun/internal/state"
	"mtun/internal/webx"
	"mtun/pkg/proto"
)

func TestHandleRuleBatchUpdateKeepsUnsetFields(t *testing.T) {
	s := newUsageTestServer(t)
	s.reg.Upsert(state.Update{
		ID: "node-a",
		Publish: []proto.PublishRule{
			{Name: "web", Proto: "tcp", Listen: 20001, Target: "127.0.0.1:80", Visibility: proto.VisibleSelf},
			{Name: "db", Proto: "tcp", Listen: 20002, Target: "127.0.0.1:5432"},
		},
	})

	rec := postJSON(t, s.handleRuleBatch,
		`{"op":"update","targets":[{"node":"node-a","name":"web"}],"bandwidth_mbps":10,"max_conns":5}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("批量修改失败: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK      bool           `json:"ok"`
		Applied int            `json:"applied"`
		Queued  int            `json:"queued"`
		Failed  []batchFailure `json:"failed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Applied != 1 || out.Queued != 1 || len(out.Failed) != 0 {
		t.Fatalf("批量结果不符: %+v", out)
	}

	n, ok := s.reg.Get("node-a")
	if !ok {
		t.Fatal("节点不存在")
	}
	var web proto.PublishRule
	for _, r := range n.Publish {
		if r.Name == "web" {
			web = r
		}
	}
	if web.BandwidthMbps != 10 || web.MaxConns != 5 {
		t.Fatalf("限速/并发未生效: %+v", web)
	}
	if web.Visibility != proto.VisibleSelf {
		t.Fatalf("未指定可见范围时不应被重置: %q", web.Visibility)
	}
	if web.Target != "127.0.0.1:80" || web.Listen != 20001 {
		t.Fatalf("其他字段被意外修改: %+v", web)
	}
}

func TestHandleRuleBatchDelete(t *testing.T) {
	s := newUsageTestServer(t)
	s.reg.Upsert(state.Update{
		ID: "node-b",
		Publish: []proto.PublishRule{
			{Name: "web", Proto: "tcp", Listen: 21001, Target: "127.0.0.1:80"},
			{Name: "db", Proto: "tcp", Listen: 21002, Target: "127.0.0.1:5432"},
		},
	})
	rec := postJSON(t, s.handleRuleBatch,
		`{"op":"delete","targets":[{"node":"node-b","name":"db"},{"node":"node-b","name":"missing"}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("批量删除失败: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Applied int            `json:"applied"`
		Failed  []batchFailure `json:"failed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Applied != 1 || len(out.Failed) != 1 || out.Failed[0].Name != "missing" {
		t.Fatalf("批量删除结果不符: %+v", out)
	}
	n, _ := s.reg.Get("node-b")
	if len(n.Publish) != 1 || n.Publish[0].Name != "web" {
		t.Fatalf("删除后规则不符: %+v", n.Publish)
	}
}

func TestHandleRuleBatchValidation(t *testing.T) {
	s := newUsageTestServer(t)
	cases := []struct {
		body string
		code int
	}{
		{`{"op":"delete","targets":[]}`, http.StatusBadRequest},
		{`{"op":"rename","targets":[{"node":"a","name":"b"}]}`, http.StatusBadRequest},
		{`{"op":"update","targets":[{"node":"a","name":"b"}]}`, http.StatusBadRequest},
		{`{"op":"delete","targets":[{"node":"","name":"b"}]}`, http.StatusBadRequest},
		{`{"op":"update","targets":[{"node":"a","name":"b"}],"visibility":"bad"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		rec := postJSON(t, s.handleRuleBatch, tc.body)
		if rec.Code != tc.code {
			t.Fatalf("body=%s 期望 %d，实际 %d（%s）", tc.body, tc.code, rec.Code, rec.Body.String())
		}
	}
}

func TestHandleBackupDownloadAndRestore(t *testing.T) {
	s, _ := newTestServer(t)
	if err := webx.SetPINFile(s.pinPath(), "123456"); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	s.handleBackup(rec, httptest.NewRequest(http.MethodGet, "/api/backup", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("导出备份失败: %d %s", rec.Code, rec.Body.String())
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("应作为附件下载: %q", cd)
	}
	ar, err := backup.Decode(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("备份内容无效: %v", err)
	}
	if ar.Role != string(config.RoleServer) {
		t.Fatalf("备份角色应为 server: %q", ar.Role)
	}

	// 改动配置后从备份恢复，确认被覆盖。
	changed := &config.Config{Role: config.RoleServer, Control: ":19999"}
	if err := config.Save(s.cfgPath, changed); err != nil {
		t.Fatal(err)
	}
	body := `{"pin":"123456","archive":` + strings.TrimSpace(rec.Body.String()) + `}`
	rec = postJSON(t, s.handleBackup, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("恢复备份失败: %d %s", rec.Code, rec.Body.String())
	}
	loaded, err := config.Load(s.cfgPath, config.RoleServer)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Control != ":10000" {
		t.Fatalf("配置未从备份恢复: control=%s", loaded.Control)
	}
}

func TestHandleBackupRestoreRequiresPIN(t *testing.T) {
	s, _ := newTestServer(t)
	rec := postJSON(t, s.handleBackup, `{"pin":"123456","archive":{"version":1,"role":"server","files":{}}}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("未设置 PIN 应返回 409: %d %s", rec.Code, rec.Body.String())
	}
}
