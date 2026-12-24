// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package agent

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"

	"mtun/internal/config"
	"mtun/pkg/proto"
)

func TestRestrictedClientCannotAddRule(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "client.yaml")
	cfg := &config.Config{Role: config.RoleClient, Node: "n1"}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	a := New(cfg, cfgPath, "", "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.applyStatus(proto.Status{JoinPending: true, JoinMessage: "等待授权"})
	rule := proto.PublishRule{Name: "web", Proto: "tcp", Listen: 10100, Target: "127.0.0.1:80"}
	if err := a.AddRule(rule); err == nil {
		t.Fatal("受限接入不应允许创建转发规则")
	}
	if len(cfg.Publish.Rules) != 0 {
		t.Fatal("受限接入的规则不应落盘")
	}

	a.applyStatus(proto.Status{})
	if err := a.AddRule(rule); err != nil {
		t.Fatalf("授权后应允许创建规则: %v", err)
	}
	if len(cfg.Publish.Rules) != 1 {
		t.Fatal("授权后规则未保存")
	}
}

func TestApplyRulesPersists(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "client.yaml")
	cfg := &config.Config{
		Role: config.RoleClient,
		Node: "n1",
		Publish: config.Publish{Rules: []proto.PublishRule{
			{Name: "old", Proto: "tcp", Listen: 10100, Target: "127.0.0.1:80"},
		}},
	}
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	a := New(cfg, cfgPath, "", "test", slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.applyRules(proto.RulesSync{Rules: []proto.PublishRule{
		{Name: "new", Proto: "http", Listen: 10101, Target: "127.0.0.1:8080"},
	}})
	loaded, err := config.Load(cfgPath, config.RoleClient)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Publish.Rules) != 1 || loaded.Publish.Rules[0].Name != "new" {
		t.Fatalf("规则未落盘: %+v", loaded.Publish.Rules)
	}
	// 服务端分配的实际端口（含自动分配回填）必须原样持久化，保证重启后端口不变。
	if loaded.Publish.Rules[0].Listen != 10101 {
		t.Fatalf("分配端口未持久化，实际 %d", loaded.Publish.Rules[0].Listen)
	}
	select {
	case <-a.restart:
		t.Fatal("applyRules 不应触发重连")
	default:
	}
}
