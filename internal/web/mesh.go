// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package web

import (
	"errors"
	"net/http"
	"strings"

	"mtun/internal/config"
	"mtun/internal/webx"
	"mtun/pkg/proto"
)

// handleMesh 返回组网概览：启用开关、虚拟网段、中继地址与各节点的访问策略。
// POST 用于在面板上运行时开关组网，落盘后立即下发给所有在线节点。
func (s *Server) handleMesh(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.writeMeshOverview(w)
	case http.MethodPost:
		s.toggleMesh(w, r)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *Server) writeMeshOverview(w http.ResponseWriter) {
	if s.ctl == nil {
		webx.WriteError(w, http.StatusInternalServerError, errors.New("控制面未初始化"))
		return
	}
	nodes := s.reg.List()
	out := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, map[string]any{
			"id":         n.ID,
			"overlay_ip": n.OverlayIP,
			"online":     n.Online,
			"ready":      n.MeshReady,
			"policy":     s.ctl.MeshPolicyOf(n.ID),
		})
	}
	cidr := s.cfg.Mesh.CIDR
	if cidr == "" {
		cidr = s.cfg.Overlay.CIDR
	}
	webx.WriteJSON(w, map[string]any{
		"enabled": s.ctl.MeshEnabled(),
		"cidr":    cidr,
		"mtu":     s.cfg.Mesh.MTU,
		"relay":   s.cfg.Relay,
		"tun":     s.cfg.Mesh.TUN,
		"nodes":   out,
	})
}

// toggleMesh 运行时开关组网：写回配置文件，并让控制面把新状态下发给所有在线客户端。
// 关闭后客户端会释放虚拟网卡，端口转发不受影响。
func (s *Server) toggleMesh(w http.ResponseWriter, r *http.Request) {
	if s.ctl == nil {
		webx.WriteError(w, http.StatusInternalServerError, errors.New("控制面未初始化"))
		return
	}
	if !isJSON(r) {
		webx.WriteError(w, http.StatusUnsupportedMediaType, errors.New("请求需为 application/json"))
		return
	}
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		webx.WriteError(w, http.StatusBadRequest, err)
		return
	}
	if req.Enabled == nil {
		webx.WriteError(w, http.StatusBadRequest, errors.New("缺少 enabled"))
		return
	}
	enabled := *req.Enabled

	s.mu.Lock()
	prev := s.cfg.Mesh.Enabled
	s.cfg.Mesh.Enabled = enabled
	saveErr := config.Save(s.cfgPath, s.cfg)
	if saveErr != nil {
		s.cfg.Mesh.Enabled = prev
	}
	s.mu.Unlock()
	if saveErr != nil {
		webx.WriteError(w, http.StatusInternalServerError, saveErr)
		return
	}

	s.ctl.SetMeshEnabled(enabled)
	s.log.Info("组网开关已更新", "enabled", enabled)
	webx.WriteJSON(w, map[string]any{"ok": true, "enabled": enabled})
}

// handleNodeMesh 保存节点的组网访问策略（允许的源节点、目标网段与端口区间）。
// 「允许访问局域网」由客户端自己声明，这里不改动。
func (s *Server) handleNodeMesh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.ctl == nil {
		webx.WriteError(w, http.StatusInternalServerError, errors.New("控制面未初始化"))
		return
	}
	if !isJSON(r) {
		webx.WriteError(w, http.StatusUnsupportedMediaType, errors.New("请求需为 application/json"))
		return
	}
	var req struct {
		Node       string            `json:"node"`
		AllowNodes []string          `json:"allow_nodes"`
		AllowCIDRs []string          `json:"allow_cidrs"`
		AllowPorts []proto.PortRange `json:"allow_ports"`
		Subnets    []string          `json:"subnets"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		webx.WriteError(w, http.StatusBadRequest, err)
		return
	}
	req.Node = strings.TrimSpace(req.Node)
	if req.Node == "" {
		webx.WriteError(w, http.StatusBadRequest, errors.New("缺少节点 ID"))
		return
	}
	policy := proto.MeshPolicy{
		AllowNodes: req.AllowNodes,
		AllowCIDRs: req.AllowCIDRs,
		AllowPorts: req.AllowPorts,
		Subnets:    req.Subnets,
	}
	if err := s.ctl.SetMeshPolicy(req.Node, policy); err != nil {
		webx.WriteError(w, http.StatusBadRequest, err)
		return
	}
	s.log.Info("节点组网策略已更新", "node", req.Node)
	webx.WriteJSON(w, map[string]any{"ok": true, "policy": s.ctl.MeshPolicyOf(req.Node)})
}
