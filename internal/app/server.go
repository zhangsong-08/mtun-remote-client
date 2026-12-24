// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sync"

	"mtun/internal/config"
	"mtun/internal/control"
	"mtun/internal/publish"
	"mtun/internal/relay"
	"mtun/internal/state"
	"mtun/internal/tunnel"
	"mtun/internal/version"
	"mtun/internal/web"
)

// randomSecret 生成 32 字节随机令牌（十六进制），用于 UDP 中继注册校验。
func randomSecret() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("生成中继令牌失败: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

func RunServer(ctx context.Context, cfg *config.Config, cfgPath string, log *slog.Logger) error {
	joinSeed, err := config.LoadJoinSecret(cfgPath)
	if err != nil {
		return err
	}
	if joinSeed == "" {
		return fmt.Errorf("服务端未设置客户端接入密码；请先运行: mtun access -c %s", cfgPath)
	}

	reg := state.New(cfg.Overlay.ServerIP, cfg.Overlay.CIDR)
	tunnels := tunnel.NewManager(log, cfg.Publish.PortRange)
	// 本地发布规则直接监听端口，对 Manager 不可见；登记后自动分配才会避开它们。
	localPorts := make([]int, 0, len(cfg.Publish.Rules))
	for _, rule := range cfg.Publish.Rules {
		localPorts = append(localPorts, rule.Listen)
	}
	tunnels.SetReservedPorts(localPorts)
	if err := tunnels.SetTrafficPath(cfgPath + ".traffic.json"); err != nil {
		// 持久化文件损坏不应阻塞服务启动：记录告警后从空统计开始。
		log.Warn("加载流量统计失败，将从空统计开始", "err", err)
	}
	ctl := control.NewServer(cfg.Control, joinSeed, cfgPath, reg, tunnels, log)
	// 访问策略（配额/带宽）以服务端 access 存储为权威来源，转发路径据此强制。
	tunnels.SetPolicyProvider(ctl.AccessPolicy)

	// 组网中继令牌：服务端启动时随机生成，仅通过 TLS 控制面下发给已认证节点。
	relayToken, err := randomSecret()
	if err != nil {
		return err
	}
	ctl.SetMesh(control.MeshOptions{
		Enabled:    cfg.Mesh.Enabled,
		CIDR:       cfg.Mesh.CIDR,
		MTU:        cfg.Mesh.MTU,
		RelayAddr:  cfg.Relay,
		RelayToken: relayToken,
	})
	if cfg.Mesh.Enabled {
		log.Info("组网已启用", "cidr", cfg.Mesh.CIDR, "relay", cfg.Relay, "mtu", cfg.Mesh.MTU)
	}

	webSrv, err := web.New(cfg, reg, tunnels, ctl, version.Version, cfgPath, log)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	start := func(name string, fn func(context.Context) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fn(ctx); err != nil && ctx.Err() == nil {
				log.Error("component stopped", "component", name, "err", err)
				cancel()
			}
		}()
	}

	start("control", ctl.Run)
	start("relay", relay.New(cfg.Relay, relayToken, log).Run)

	for _, rule := range cfg.Publish.Rules {
		if rule.Listen <= 0 {
			continue
		}
		proxy, err := publish.NewTCPProxy(rule, log)
		if err != nil {
			return err
		}
		start("publish/"+rule.Name, proxy.Run)
	}

	start("web", webSrv.Run)

	// 启动后异步尝试注册自启动，best-effort：失败仅记录不阻塞。
	go ensureAutostart("server", cfgPath, log)

	log.Info("mtun server started",
		"control", cfg.Control,
		"relay", cfg.Relay,
		"dashboard", "http://"+cfg.Dashboard,
	)

	<-ctx.Done()
	tunnels.Close()
	wg.Wait()
	log.Info("mtun server stopped")
	return nil
}
