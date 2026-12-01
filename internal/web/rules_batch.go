// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"mtun/internal/config"
	"mtun/internal/pending"
	"mtun/internal/webx"
	"mtun/pkg/proto"
)

// maxBatchTargets 限制单次批量操作的目标数量，避免一次请求拖住控制面。
const maxBatchTargets = 200

type batchTarget struct {
	Node string `json:"node"`
	Name string `json:"name"`
}

type batchFailure struct {
	Node  string `json:"node"`
	Name  string `json:"name"`
	Error string `json:"error"`
}

// handleRuleBatch 批量删除规则，或批量修改可见范围/带宽上限/并发上限。
// 逐条复用单条规则变更逻辑，离线节点仍走既有排队语义。
func (s *Server) handleRuleBatch(w http.ResponseWriter, r *http.Request) {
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
		Op            string        `json:"op"`
		Targets       []batchTarget `json:"targets"`
		Visibility    *string       `json:"visibility"`
		VisibleTo     []string      `json:"visible_to"`
		BandwidthMbps *int          `json:"bandwidth_mbps"`
		MaxConns      *int          `json:"max_conns"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		webx.WriteError(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}

	op := strings.ToLower(strings.TrimSpace(req.Op))
	if op != "delete" && op != "update" {
		webx.WriteError(w, http.StatusBadRequest, errors.New("op 只能是 delete 或 update"))
		return
	}
	if op == "update" && req.Visibility == nil && req.BandwidthMbps == nil && req.MaxConns == nil {
		webx.WriteError(w, http.StatusBadRequest, errors.New("批量修改至少需要可见范围、带宽上限或并发上限中的一项"))
		return
	}
	if req.Visibility != nil {
		if _, _, err := config.NormalizeVisibility(*req.Visibility, req.VisibleTo); err != nil {
			webx.WriteError(w, http.StatusBadRequest, err)
			return
		}
	}

	seen := make(map[string]struct{}, len(req.Targets))
	targets := make([]batchTarget, 0, len(req.Targets))
	for _, t := range req.Targets {
		t.Node = strings.TrimSpace(t.Node)
		t.Name = strings.TrimSpace(t.Name)
		if t.Node == "" || t.Name == "" {
			webx.WriteError(w, http.StatusBadRequest, errors.New("每个目标都需要节点 ID 与规则名称"))
			return
		}
		key := t.Node + "\x00" + t.Name
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		targets = append(targets, t)
	}
	if len(targets) == 0 {
		webx.WriteError(w, http.StatusBadRequest, errors.New("缺少要操作的规则"))
		return
	}
	if len(targets) > maxBatchTargets {
		webx.WriteError(w, http.StatusBadRequest, fmt.Errorf("单次最多操作 %d 条规则", maxBatchTargets))
		return
	}

	// 未指定可见范围时不改动该字段（vis 留空即跳过）。
	var vis string
	var visTo []string
	if req.Visibility != nil {
		vis, visTo, _ = config.NormalizeVisibility(*req.Visibility, req.VisibleTo)
	}

	applied, queued := 0, 0
	failed := make([]batchFailure, 0)
	for _, t := range targets {
		change, err := s.batchOp(t, op, vis, visTo, req.BandwidthMbps, req.MaxConns)
		if err == nil {
			var online bool
			_, online, err = s.ctl.ApplyRuleChange(t.Node, change)
			if err == nil {
				applied++
				if !online {
					queued++
				}
				continue
			}
		}
		failed = append(failed, batchFailure{Node: t.Node, Name: t.Name, Error: err.Error()})
	}

	s.log.Info("批量规则操作完成", "op", op, "total", len(targets), "applied", applied, "failed", len(failed))
	webx.WriteJSON(w, map[string]any{
		"ok":      len(failed) == 0,
		"applied": applied,
		"queued":  queued,
		"failed":  failed,
	})
}

// batchOp 构造单条规则变更；批量修改时先取节点现有规则再合并字段。
func (s *Server) batchOp(t batchTarget, op, vis string, visTo []string, bandwidth, maxConns *int) (pending.Op, error) {
	if op == "delete" {
		return pending.Op{Op: "delete", Rule: proto.PublishRule{Name: t.Name}}, nil
	}
	rules, _, err := s.ctl.RuleSpecs(t.Node)
	if err != nil {
		return pending.Op{}, err
	}
	for _, rule := range rules {
		if rule.Name != t.Name {
			continue
		}
		if vis != "" {
			rule.Visibility = vis
			rule.VisibleTo = visTo
		}
		if bandwidth != nil {
			rule.BandwidthMbps = *bandwidth
		}
		if maxConns != nil {
			rule.MaxConns = *maxConns
		}
		if err := config.ValidateRule(rule); err != nil {
			return pending.Op{}, err
		}
		return pending.Op{Op: "update", Rule: rule}, nil
	}
	return pending.Op{}, fmt.Errorf("规则 %q 不存在", t.Name)
}
