// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mtun/internal/config"
	"mtun/internal/control"
	"mtun/internal/state"
	"mtun/internal/tunnel"
)

// newUsageTestServer 构造带控制面与隧道管理器的服务端，用于访问策略 / 用量接口测试。
func newUsageTestServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "server.yaml")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := state.New("100.64.0.1", "100.64.0.0/10")
	tunnels := tunnel.NewManager(log, "")
	t.Cleanup(tunnels.Close)
	cfg := &config.Config{Role: config.RoleServer, Dashboard: "127.0.0.1:10004", Control: ":10000"}
	return &Server{
		cfg:     cfg,
		cfgPath: cfgPath,
		reg:     reg,
		tunnels: tunnels,
		ctl:     control.NewServer(":0", "", cfgPath, reg, tunnels, log),
		log:     log,
	}
}

func getNodes(t *testing.T, s *Server) []nodeView {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleNodes(rec, httptest.NewRequest(http.MethodGet, "/api/nodes", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/nodes 状态码 = %d, body=%s", rec.Code, rec.Body.String())
	}
	var out []nodeView
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("解析节点列表失败: %v", err)
	}
	return out
}

// TR-6.1：POST 访问策略带配额/带宽字段后，节点状态接口返回相同值。
func TestNodeAccessQuotaBandwidthRoundTrip(t *testing.T) {
	s := newUsageTestServer(t)
	s.reg.Upsert(state.Update{ID: "n", Now: time.Now()})

	rec := postJSON(t, s.handleNodeAccess, `{
		"id":"n",
		"quota_daily_mb":100,
		"quota_weekly_mb":500,
		"quota_monthly_mb":2000,
		"bandwidth_mbps":10
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST 状态码 = %d, body=%s", rec.Code, rec.Body.String())
	}

	nodes := getNodes(t, s)
	if len(nodes) != 1 {
		t.Fatalf("节点数 = %d, 期望 1", len(nodes))
	}
	got := nodes[0].Access
	if got.QuotaDailyMB != 100 || got.QuotaWeeklyMB != 500 ||
		got.QuotaMonthlyMB != 2000 || got.BandwidthMbps != 10 {
		t.Fatalf("配额/带宽回读不一致: %+v", got)
	}
	if nodes[0].Usage.Exceeded {
		t.Fatal("未产生流量时不应标记超限")
	}
}

// TR-6.2：节点用量达到配额后，状态接口返回超限标记。
func TestNodeUsageExceededFlag(t *testing.T) {
	s := newUsageTestServer(t)
	s.reg.Upsert(state.Update{ID: "n", Now: time.Now()})

	if rec := postJSON(t, s.handleNodeAccess, `{"id":"n","quota_daily_mb":1}`); rec.Code != http.StatusOK {
		t.Fatalf("POST 状态码 = %d, body=%s", rec.Code, rec.Body.String())
	}

	// 通过用量持久化文件注入 2MB 日用量（超过 1MB 配额）。
	now := time.Now()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	week := day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	const twoMB = 2 * 1024 * 1024
	traffic := fmt.Sprintf(`{"version":1,"nodes":{"n":{
		"day_start":%d,"week_start":%d,"month_start":%d,
		"day_bytes":%d,"weekly_bytes":%d,"monthly_bytes":%d,"total_bytes":%d
	}}}`,
		day.Unix(), week.Unix(), month.Unix(), twoMB, twoMB, twoMB, twoMB)
	trafficPath := filepath.Join(t.TempDir(), "traffic.json")
	if err := os.WriteFile(trafficPath, []byte(traffic), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.tunnels.SetTrafficPath(trafficPath); err != nil {
		t.Fatal(err)
	}

	nodes := getNodes(t, s)
	if len(nodes) != 1 {
		t.Fatalf("节点数 = %d, 期望 1", len(nodes))
	}
	if !nodes[0].Usage.Exceeded {
		t.Fatal("日用量 2MB 超过 1MB 配额，应标记超限")
	}
	if mb := nodes[0].Usage.DayMB; mb < 1.9 || mb > 2.1 {
		t.Fatalf("日用量展示 = %.2f MB, 期望约 2 MB", mb)
	}
}
