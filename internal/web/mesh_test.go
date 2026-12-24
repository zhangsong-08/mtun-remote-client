// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"mtun/internal/control"
	"mtun/internal/state"
)

func boolPtr(v bool) *bool { return &v }

func TestHandleNodeMeshSavesPolicy(t *testing.T) {
	s := newUsageTestServer(t)
	s.reg.Upsert(state.Update{ID: "node-a", MeshPubKey: "pub", MeshReady: boolPtr(true)})

	body := `{"node":"node-a","allow_nodes":["node-b"],"allow_cidrs":["10.0.0.0/8"],` +
		`"allow_ports":[{"from":8000,"to":8100}]}`
	rec := postJSON(t, s.handleNodeMesh, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("保存策略失败: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK     bool `json:"ok"`
		Policy struct {
			AllowNodes []string `json:"allow_nodes"`
			AllowCIDRs []string `json:"allow_cidrs"`
		} `json:"policy"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || len(out.Policy.AllowNodes) != 1 || out.Policy.AllowCIDRs[0] != "10.0.0.0/8" {
		t.Fatalf("返回的策略不符: %+v", out)
	}
	if got := s.ctl.MeshPolicyOf("node-a"); len(got.AllowPorts) != 1 || got.AllowPorts[0].From != 8000 {
		t.Fatalf("策略未生效: %+v", got)
	}
}

func TestHandleNodeMeshValidation(t *testing.T) {
	s := newUsageTestServer(t)
	s.reg.Upsert(state.Update{ID: "node-a"})
	cases := []string{
		`{"node":"","allow_cidrs":[]}`,
		`{"node":"node-a","allow_cidrs":["not-a-cidr"]}`,
		`{"node":"missing","allow_cidrs":[]}`,
		`{"node":"node-a","allow_ports":[{"from":70000,"to":80000}]}`,
	}
	for _, body := range cases {
		rec := postJSON(t, s.handleNodeMesh, body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body=%s 期望 400，实际 %d（%s）", body, rec.Code, rec.Body.String())
		}
	}
}

func TestHandleMeshOverview(t *testing.T) {
	s := newUsageTestServer(t)
	s.cfg.Mesh.CIDR = "100.64.0.0/10"
	s.reg.Upsert(state.Update{ID: "node-a", MeshPubKey: "pub", MeshReady: boolPtr(true)})
	s.ctl.SetMesh(control.MeshOptions{
		Enabled:    true,
		CIDR:       "100.64.0.0/10",
		MTU:        1280,
		RelayAddr:  ":10002",
		RelayToken: "test-token",
	})

	rec := httptest.NewRecorder()
	s.handleMesh(rec, httptest.NewRequest(http.MethodGet, "/api/mesh", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("读取组网概览失败: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Enabled bool   `json:"enabled"`
		CIDR    string `json:"cidr"`
		Relay   string `json:"relay"`
		Nodes   []struct {
			ID    string `json:"id"`
			Ready bool   `json:"ready"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Enabled || out.CIDR == "" || len(out.Nodes) != 1 || !out.Nodes[0].Ready {
		t.Fatalf("组网概览不符: %+v", out)
	}
}

func TestHandleMeshToggle(t *testing.T) {
	s := newUsageTestServer(t)
	s.ctl.SetMesh(control.MeshOptions{Enabled: true, CIDR: "100.64.0.0/10", MTU: 1280})
	s.cfg.Mesh.Enabled = true

	rec := postJSON(t, s.handleMesh, `{"enabled":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("关闭组网失败: %d %s", rec.Code, rec.Body.String())
	}
	if s.ctl.MeshEnabled() {
		t.Fatal("控制面仍在启用组网")
	}
	if s.cfg.Mesh.Enabled {
		t.Fatal("内存配置未更新")
	}
	data, err := os.ReadFile(s.cfgPath)
	if err != nil {
		t.Fatalf("读取配置文件失败: %v", err)
	}
	if !strings.Contains(string(data), "enabled: false") {
		t.Fatalf("开关未落盘: %s", data)
	}

	// 缺少 enabled 字段时必须拒绝，避免误把组网关掉。
	rec = postJSON(t, s.handleMesh, `{}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("缺少 enabled 期望 400，实际 %d", rec.Code)
	}
}
