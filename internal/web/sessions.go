// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"mtun/internal/tunnel"
	"mtun/internal/webx"
)

// handleSessions 返回当前活跃的外部连接，供面板实时展示。
func (s *Server) handleSessions(w http.ResponseWriter, _ *http.Request) {
	if s.tunnels == nil {
		webx.WriteJSON(w, []tunnel.Session{})
		return
	}
	webx.WriteJSON(w, s.tunnels.Sessions())
}

// handleSessionClose 主动断开指定会话。
func (s *Server) handleSessionClose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		webx.WriteError(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	if req.ID == "" {
		webx.WriteError(w, http.StatusBadRequest, errors.New("缺少会话 ID"))
		return
	}
	if s.tunnels == nil {
		webx.WriteError(w, http.StatusServiceUnavailable, errors.New("会话管理未启用"))
		return
	}
	if err := s.tunnels.CloseSession(req.ID); err != nil {
		webx.WriteError(w, http.StatusNotFound, err)
		return
	}
	webx.WriteJSON(w, map[string]bool{"ok": true})
}

// handleUsageHistory 返回节点（不指定 node 时为全部汇总）的每分钟流量增量。
func (s *Server) handleUsageHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	node := strings.TrimSpace(r.URL.Query().Get("node"))
	points := []tunnel.UsagePoint{}
	if s.tunnels != nil {
		points = s.tunnels.UsageHistory(node)
	}
	webx.WriteJSON(w, map[string]any{
		"node":     node,
		"interval": 60,
		"points":   points,
	})
}
