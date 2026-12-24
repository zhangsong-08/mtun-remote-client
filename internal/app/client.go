// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"log/slog"
	"sync"

	"mtun/internal/agent"
	"mtun/internal/clientweb"
	"mtun/internal/config"
	"mtun/internal/mesh"
	"mtun/internal/punch"
	"mtun/internal/version"
	"mtun/internal/wg"
)

// RunClient 启动客户端：连接监管、本地控制台以及数据面占位模块。
func RunClient(ctx context.Context, cfg *config.Config, cfgPath string, log *slog.Logger) error {
	joinSeed, err := config.LoadJoinSecret(cfgPath)
	if err != nil {
		return err
	}
	if joinSeed == "" {
		log.Warn("尚未配置接入密码，请在客户端控制台添加服务端与接入密码")
	}

	log.Info("mtun client starting",
		"node", cfg.Node,
		"server", cfg.Server,
		"dashboard", "http://"+cfg.Dashboard,
	)

	device := wg.NewNoop(log)
	if err := device.Up(); err != nil {
		return err
	}
	defer device.Close()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var group sync.WaitGroup
	start := func(name string, fn func(context.Context) error) {
		group.Add(1)
		go func() {
			defer group.Done()
			if err := fn(ctx); err != nil && ctx.Err() == nil {
				log.Error("component stopped", "component", name, "err", err)
				cancel()
			}
		}()
	}

	path := punch.NewManager(log)
	start("path", path.Run)

	ag := agent.New(cfg, cfgPath, joinSeed, version.Version, log)

	// 组网：本地生成/加载 X25519 密钥，服务端下发虚拟 IP 后再创建虚拟网卡。
	if cfg.Mesh.Enabled {
		keys, keyErr := mesh.LoadOrCreateKey(cfgPath + ".netkey")
		if keyErr != nil {
			log.Warn("组网密钥不可用，组网停用", "err", keyErr)
		} else if eng, engErr := mesh.New(mesh.Options{
			NodeID:  cfg.Node,
			Keys:    keys,
			Enabled: true,
			TunName: cfg.Mesh.TUN,
			MTU:     cfg.Mesh.MTU,
			Log:     log,
		}); engErr != nil {
			log.Warn("组网引擎初始化失败，组网停用", "err", engErr)
		} else {
			ag.SetMesh(eng)
			defer eng.Close()
			start("mesh", eng.Run)
		}
	}

	webSrv, err := clientweb.New(cfg.Dashboard, ag, cfgPath, log)
	if err != nil {
		return err
	}
	start("agent", ag.Run)
	start("web", webSrv.Run)

	// 启动后异步尝试注册自启动，best-effort：失败仅记录不阻塞。
	go ensureAutostart("client", cfgPath, log)

	for _, route := range cfg.Routes {
		log.Info("route advertised", "cidr", route, "note", "子网路由将在 M4 生效")
	}

	<-ctx.Done()
	group.Wait()
	log.Info("mtun client stopped")
	return nil
}
