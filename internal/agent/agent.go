// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"mtun/internal/config"
	"mtun/internal/control"
	"mtun/internal/mesh"
	"mtun/internal/secret"
	"mtun/pkg/proto"
)

// Status 是客户端控制台展示的全部状态，只包含本客户端的规则，
// 以及与「网络」页相关的、按可见性过滤后的其他节点。
type Status struct {
	Version          string `json:"version"`
	Node             string `json:"node"`
	Server           string `json:"server"`
	Dashboard        string `json:"dashboard"`
	HasAccess        bool   `json:"has_access"`
	Connected        bool   `json:"connected"`
	Error            string `json:"error,omitempty"`
	NodeID           string `json:"node_id,omitempty"`
	OverlayIP        string `json:"overlay_ip,omitempty"`
	Path             string `json:"path,omitempty"`
	ConnectedSeconds int64  `json:"connected_seconds"`
	// JoinPending 表示没有接入密码、已提交申请且正在等待服务端批准。
	JoinPending bool             `json:"join_pending"`
	JoinMessage string           `json:"join_message,omitempty"`
	Rules       []RuleStatus     `json:"rules"`
	Peers       []proto.PeerNode `json:"peers"`
	// Mesh 是组网数据面状态；未启用组网时为 nil。
	Mesh *mesh.Status `json:"mesh,omitempty"`
	// MeshEnabled 是本机是否参与组网（面板开关状态），与服务端下发的开关共同决定是否建卡。
	MeshEnabled bool `json:"mesh_enabled"`
	// MeshAllowLAN 是本机声明的局域网访问开关（本期仅声明，不转发）。
	MeshAllowLAN bool `json:"mesh_allow_lan"`
}

type RuleStatus struct {
	Name          string   `json:"name"`
	Proto         string   `json:"proto"`
	Listen        int      `json:"listen"`
	Target        string   `json:"target"`
	State         string   `json:"state"`
	Message       string   `json:"message,omitempty"`
	Visibility    string   `json:"visibility"`
	VisibleTo     []string `json:"visible_to,omitempty"`
	BandwidthMbps int      `json:"bandwidth_mbps,omitempty"`
	MaxConns      int      `json:"max_conns,omitempty"`
}

// Agent 监管客户端与服务端的连接：配置变化后持久化并重连。
type Agent struct {
	mu         sync.Mutex
	cfg        *config.Config
	cfgPath    string
	joinSecret string
	version    string
	log        *slog.Logger
	restart    chan struct{}
	up         bool
	lastErr    string
	self       proto.SelfInfo
	statuses   []proto.RuleStatus
	peers      []proto.PeerNode
	since      time.Time
	joinAsked  bool
	joinMsg    string
	mesh       *mesh.Engine
	meshCancel context.CancelFunc
	// ctx 是 Agent 的生命周期上下文，组网引擎跟随它启停。
	ctx context.Context
}

// startMeshLocked 创建并启动组网引擎，调用方需持有 a.mu。
// 服务端是否启用组网由下发的 NetConfig 决定，这里只负责本机数据面。
func (a *Agent) startMeshLocked() (*mesh.Engine, error) {
	if a.mesh != nil {
		return a.mesh, nil
	}
	if a.ctx == nil {
		return nil, errors.New("客户端尚未启动，暂时无法启用组网")
	}
	keys, err := mesh.LoadOrCreateKey(a.cfgPath + ".netkey")
	if err != nil {
		return nil, fmt.Errorf("组网密钥不可用: %w", err)
	}
	eng, err := mesh.New(mesh.Options{
		NodeID:  a.cfg.Node,
		Keys:    keys,
		Enabled: true,
		TunName: a.cfg.Mesh.TUN,
		MTU:     a.cfg.Mesh.MTU,
		Log:     a.log,
	})
	if err != nil {
		return nil, fmt.Errorf("组网引擎初始化失败: %w", err)
	}
	a.mesh = eng
	ctx, cancel := context.WithCancel(a.ctx)
	a.meshCancel = cancel
	go func() { _ = eng.Run(ctx) }()
	return eng, nil
}

// SetMeshEnabled 运行时开关本机组网：落盘配置后创建或释放虚拟网卡，并重连同步服务端。
// 关闭组网不会影响端口转发。
func (a *Agent) SetMeshEnabled(enabled bool) error {
	a.mu.Lock()
	if a.cfg.Mesh.Enabled == enabled {
		a.mu.Unlock()
		return nil
	}
	prev := a.cfg.Mesh.Enabled
	a.cfg.Mesh.Enabled = enabled
	if err := config.Save(a.cfgPath, a.cfg); err != nil {
		a.cfg.Mesh.Enabled = prev
		a.mu.Unlock()
		return err
	}
	var closing *mesh.Engine
	var stopCancel context.CancelFunc
	if enabled {
		if _, err := a.startMeshLocked(); err != nil {
			a.cfg.Mesh.Enabled = prev
			_ = config.Save(a.cfgPath, a.cfg)
			a.mu.Unlock()
			return err
		}
	} else {
		closing = a.mesh
		stopCancel = a.meshCancel
		a.mesh = nil
		a.meshCancel = nil
	}
	a.mu.Unlock()
	if stopCancel != nil {
		// 先停组网协程，再释放设备，避免读写协程与网卡释放并发。
		stopCancel()
	}
	if closing != nil {
		_ = closing.Close()
	}
	a.log.Info("组网开关已更新", "enabled", enabled)
	a.trigger()
	return nil
}

// meshEngine 返回当前组网引擎（可能为 nil）。
func (a *Agent) meshEngine() *mesh.Engine {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mesh
}

// applyNet 应用服务端下发的组网配置。
func (a *Agent) applyNet(cfg proto.NetConfig) {
	// 服务端下发的 relay 地址可能只有端口（如 ":10002"），用本机连接的服务端主机补全。
	cfg.RelayAddr = relayEndpoint(a.cfg.Server, cfg.RelayAddr)
	if eng := a.meshEngine(); eng != nil {
		eng.SetNetConfig(cfg)
	}
}

// applyPassword 保存服务端下发的新接入密码，并立即用新密码重连，
// 避免管理员在服务端改密后客户端仍持旧密码被 TLS 握手拒绝。
func (a *Agent) applyPassword(pw string) {
	pw = strings.TrimSpace(pw)
	if pw == "" {
		return
	}
	if err := config.SaveJoinPassword(a.cfgPath, pw); err != nil {
		a.log.Warn("保存服务端下发的新接入密码失败", "err", err)
		return
	}
	a.mu.Lock()
	a.joinSecret = secret.Seed(pw)
	a.mu.Unlock()
	a.log.Info("已接收服务端下发的新接入密码，正在重连")
	a.trigger()
}

// relayEndpoint 把只带端口的中继地址补全为服务端主机:端口。
func relayEndpoint(server, relayAddr string) string {
	host, port, err := net.SplitHostPort(relayAddr)
	if err != nil {
		return relayAddr
	}
	if host != "" && host != "0.0.0.0" && host != "::" {
		return relayAddr
	}
	serverHost, _, err := net.SplitHostPort(server)
	if err != nil || serverHost == "" {
		return relayAddr
	}
	return net.JoinHostPort(serverHost, port)
}

func New(cfg *config.Config, cfgPath, joinSecret, version string, log *slog.Logger) *Agent {
	return &Agent{
		cfg:        cfg,
		cfgPath:    cfgPath,
		joinSecret: joinSecret,
		version:    version,
		log:        log,
		restart:    make(chan struct{}, 1),
	}
}

func (a *Agent) Run(ctx context.Context) error {
	backoff := time.Second

	a.mu.Lock()
	a.ctx = ctx
	startMesh := a.cfg.Mesh.Enabled
	if startMesh {
		if _, err := a.startMeshLocked(); err != nil {
			a.log.Warn("组网未启用，端口转发不受影响", "err", err)
		}
	}
	a.mu.Unlock()
	const maxBackoff = 30 * time.Second
	const resetAfter = time.Minute

	var lastSuccess time.Time

	for {
		if ctx.Err() != nil {
			return nil
		}

		server, token, rules := a.params()
		switch {
		case server == "":
			a.setDown("尚未配置服务端地址，请在本机控制台添加")
			if !a.waitRestart(ctx) {
				return nil
			}
			backoff = time.Second
			continue
		case token == "":
			// 没有接入密码：走「申请接入」通道，由服务端管理员在面板批准。
			a.setDown("尚未配置接入密码，正在向服务端申请接入")
			a.setJoinState(true, "正在向服务端提交接入申请…")
			pw, reqErr := control.RequestAccess(ctx, server, a.cfg.Node, a.version,
				func(p proto.JoinPending) {
					msg := p.Message
					if msg == "" {
						msg = "已提交接入申请，等待管理员批准"
					}
					a.setJoinState(true, msg)
				}, a.log)
			if reqErr != nil {
				if ctx.Err() != nil {
					return nil
				}
				a.setJoinState(false, "")
				a.setDown("接入申请未通过：" + reqErr.Error())
				a.log.Warn("接入申请失败，稍后重试", "err", reqErr)
				select {
				case <-ctx.Done():
					return nil
				case <-a.restart:
					backoff = time.Second
				case <-time.After(30 * time.Second):
				}
				continue
			}
			// 同时保存哈希（握手用）与明文（本机控制台可随时查看）。
			if err := config.SaveJoinPassword(a.cfgPath, pw); err != nil {
				a.setJoinState(false, "")
				a.setDown("接入申请已批准，但保存密码失败：" + err.Error())
				a.log.Warn("保存接入密码失败", "err", err)
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(10 * time.Second):
				}
				continue
			}
			a.mu.Lock()
			a.joinSecret = secret.Seed(pw)
			a.mu.Unlock()
			a.setJoinState(false, "")
			a.log.Info("接入申请已获批准，正在建立连接")
			backoff = time.Second
			continue
		}

		runCtx, cancel := context.WithCancel(ctx)
		client := control.NewClient(server, token, a.cfg.Node, a.version, rules,
			a.applyStatus, a.applyPeers, a.applyAcl, a.applyRules, a.log)
		if eng := a.meshEngine(); eng != nil {
			client.SetMesh(eng.PubKey(), eng.Ready, a.cfg.Mesh.AllowLAN, a.applyNet)
		}
		client.SetPasswordHandler(a.applyPassword)
		done := make(chan error, 1)
		go func() { done <- client.Run(runCtx) }()

		select {
		case <-ctx.Done():
			cancel()
			<-done
			return nil
		case <-a.restart:
			cancel()
			<-done
			backoff = time.Second // 配置变更后立即重连
			continue
		case err := <-done:
			cancel()
			if err != nil {
				a.setDown(err.Error())
				a.log.Warn("控制面连接中断（指数退避重连）", "err", err, "backoff", backoff)
			} else {
				a.setDown("连接已断开")
			}
			// 上次成功连接已过去一段时间，重置退避
			if !lastSuccess.IsZero() && time.Since(lastSuccess) > resetAfter {
				backoff = time.Second
			}
			if a.up {
				lastSuccess = time.Now()
				backoff = time.Second // 刚连上又断，重置
			} else {
				// 指数退避 + 抖动
				if backoff < maxBackoff {
					backoff *= 2
					if backoff > maxBackoff {
						backoff = maxBackoff
					}
				}
			}
			select {
			case <-ctx.Done():
				return nil
			case <-a.restart:
				backoff = time.Second
				continue
			case <-time.After(backoff):
			}
		}
	}
}

func (a *Agent) params() (string, string, []proto.PublishRule) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.Server, a.joinSecret, append([]proto.PublishRule(nil), a.cfg.Publish.Rules...)
}

func (a *Agent) applyStatus(st proto.Status) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.up {
		a.since = time.Now()
	}
	a.up = true
	a.lastErr = ""
	a.self = st.Self
	a.statuses = st.Rules
}

// applyPeers 保存服务端推送的可见节点与共享规则，供「网络」页展示。
func (a *Agent) applyPeers(p proto.Peers) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.peers = append([]proto.PeerNode(nil), p.Nodes...)
}

// applyAcl 接收服务端下发的可见范围修改并落盘，避免重连后回退。
func (a *Agent) applyAcl(u proto.AclUpdate) {
	visibility, visibleTo, err := config.NormalizeVisibility(u.Visibility, u.VisibleTo)
	if err != nil {
		a.log.Warn("忽略非法的可见范围下发", "rule", u.Name, "err", err)
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	for i := range a.cfg.Publish.Rules {
		if a.cfg.Publish.Rules[i].Name != u.Name {
			continue
		}
		prevVis := a.cfg.Publish.Rules[i].Visibility
		prevTo := a.cfg.Publish.Rules[i].VisibleTo
		a.cfg.Publish.Rules[i].Visibility = visibility
		a.cfg.Publish.Rules[i].VisibleTo = visibleTo
		if err := config.Save(a.cfgPath, a.cfg); err != nil {
			a.cfg.Publish.Rules[i].Visibility = prevVis
			a.cfg.Publish.Rules[i].VisibleTo = prevTo
			a.log.Warn("保存服务端下发的可见范围失败", "rule", u.Name, "err", err)
			return
		}
		a.log.Info("服务端已修改规则可见范围", "rule", u.Name, "visibility", visibility)
		return
	}
}

// applyRules 接收服务端增删改后的规则列表并落盘，不触发重连。
func (a *Agent) applyRules(u proto.RulesSync) {
	a.mu.Lock()
	defer a.mu.Unlock()

	prev := a.cfg.Publish.Rules
	a.cfg.Publish.Rules = append([]proto.PublishRule(nil), u.Rules...)
	if err := config.Save(a.cfgPath, a.cfg); err != nil {
		a.cfg.Publish.Rules = prev
		a.log.Warn("保存服务端下发的规则失败", "err", err)
		return
	}
	a.log.Info("服务端已更新转发规则", "rules", len(u.Rules))
}

func (a *Agent) setDown(msg string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.up = false
	a.lastErr = msg
	a.self = proto.SelfInfo{}
	a.statuses = nil
	a.peers = nil
}

// setJoinState 记录「申请接入」进度，供客户端面板展示。
func (a *Agent) setJoinState(pending bool, msg string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.joinAsked = pending
	a.joinMsg = msg
}

func (a *Agent) waitRestart(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-a.restart:
		return true
	}
}

func (a *Agent) trigger() {
	select {
	case a.restart <- struct{}{}:
	default:
	}
}

// SetServer 保存服务端地址与接入密码；password 为空表示不修改。
func (a *Agent) SetServer(server, password string) error {
	server = strings.TrimSpace(server)
	password = strings.TrimSpace(password)
	if server == "" {
		return fmt.Errorf("服务端地址不能为空，格式如 1.2.3.4:10000")
	}
	if _, _, err := net.SplitHostPort(server); err != nil {
		return fmt.Errorf("服务端地址需为 host:port：%w", err)
	}
	if password != "" {
		if err := config.ValidateJoinPassword(password); err != nil {
			return err
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	a.cfg.Server = server
	if password != "" {
		a.joinSecret = secret.Seed(password)
	}
	if err := config.Save(a.cfgPath, a.cfg); err != nil {
		return err
	}
	if password != "" {
		// 哈希用于握手，明文写入 <配置>.joinplain（0600）供本机控制台查看。
		if err := config.SaveJoinPassword(a.cfgPath, password); err != nil {
			return err
		}
	}
	a.log.Info("服务端配置已更新", "server", server)
	a.trigger()
	return nil
}

// AddRule 校验并保存一条转发规则，随后重连让服务端开始监听端口。
func (a *Agent) AddRule(rule proto.PublishRule) error {
	rule.Name = strings.TrimSpace(rule.Name)
	rule.Proto = strings.ToLower(strings.TrimSpace(rule.Proto))
	rule.Target = strings.TrimSpace(rule.Target)
	if rule.Proto == "" {
		rule.Proto = "tcp"
	}
	visibility, visibleTo, err := config.NormalizeVisibility(rule.Visibility, rule.VisibleTo)
	if err != nil {
		return err
	}
	rule.Visibility = visibility
	rule.VisibleTo = visibleTo
	if err := config.ValidateRule(rule); err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	for _, r := range a.cfg.Publish.Rules {
		if r.Name == rule.Name {
			return fmt.Errorf("规则名称 %q 已存在", rule.Name)
		}
		// Listen==0 表示留空待服务端自动分配，不参与本地端口冲突判断。
		if r.Listen != 0 && rule.Listen != 0 && r.Listen == rule.Listen {
			return fmt.Errorf("公网端口 %d 已被规则 %q 使用", rule.Listen, r.Name)
		}
	}
	a.cfg.Publish.Rules = append(a.cfg.Publish.Rules, rule)
	if err := config.Save(a.cfgPath, a.cfg); err != nil {
		a.cfg.Publish.Rules = a.cfg.Publish.Rules[:len(a.cfg.Publish.Rules)-1]
		return err
	}
	a.log.Info("转发规则已添加", "name", rule.Name, "listen", rule.Listen, "target", rule.Target)
	a.trigger()
	return nil
}

// DeleteRule 删除一条转发规则。
func (a *Agent) DeleteRule(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("规则名称不能为空")
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	idx := -1
	for i, r := range a.cfg.Publish.Rules {
		if r.Name == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("规则 %q 不存在", name)
	}
	removed := a.cfg.Publish.Rules[idx]
	a.cfg.Publish.Rules = append(a.cfg.Publish.Rules[:idx], a.cfg.Publish.Rules[idx+1:]...)
	if err := config.Save(a.cfgPath, a.cfg); err != nil {
		a.cfg.Publish.Rules = append(a.cfg.Publish.Rules, proto.PublishRule{})
		copy(a.cfg.Publish.Rules[idx+1:], a.cfg.Publish.Rules[idx:])
		a.cfg.Publish.Rules[idx] = removed
		return err
	}
	a.log.Info("转发规则已删除", "name", name)
	a.trigger()
	return nil
}

// DeleteRules 批量删除本机转发规则：只落盘一次并重连一次。
func (a *Agent) DeleteRules(names []string) (int, error) {
	want := make(map[string]struct{}, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			want[name] = struct{}{}
		}
	}
	if len(want) == 0 {
		return 0, fmt.Errorf("请至少选择一条规则")
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	kept := make([]proto.PublishRule, 0, len(a.cfg.Publish.Rules))
	removed := 0
	for _, r := range a.cfg.Publish.Rules {
		if _, ok := want[r.Name]; ok {
			removed++
			continue
		}
		kept = append(kept, r)
	}
	if removed == 0 {
		return 0, fmt.Errorf("选中的规则已不存在，请刷新后重试")
	}
	prev := a.cfg.Publish.Rules
	a.cfg.Publish.Rules = kept
	if err := config.Save(a.cfgPath, a.cfg); err != nil {
		a.cfg.Publish.Rules = prev
		return 0, err
	}
	a.log.Info("转发规则已批量删除", "removed", removed)
	a.trigger()
	return removed, nil
}

// SetRuleVisibility 修改本机规则的可见范围并落盘，随后重连让服务端刷新 peers。
func (a *Agent) SetRuleVisibility(name, visibility string, visibleTo []string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("规则名称不能为空")
	}
	visibility, visibleTo, err := config.NormalizeVisibility(visibility, visibleTo)
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	for i := range a.cfg.Publish.Rules {
		if a.cfg.Publish.Rules[i].Name != name {
			continue
		}
		prevVis := a.cfg.Publish.Rules[i].Visibility
		prevTo := a.cfg.Publish.Rules[i].VisibleTo
		a.cfg.Publish.Rules[i].Visibility = visibility
		a.cfg.Publish.Rules[i].VisibleTo = visibleTo
		if err := config.Save(a.cfgPath, a.cfg); err != nil {
			a.cfg.Publish.Rules[i].Visibility = prevVis
			a.cfg.Publish.Rules[i].VisibleTo = prevTo
			return err
		}
		a.log.Info("规则可见范围已更新", "rule", name, "visibility", visibility)
		a.trigger()
		return nil
	}
	return fmt.Errorf("规则 %q 不存在", name)
}

// SetAllowLAN 修改本机「允许其他节点访问局域网设备」的声明，落盘后重连让服务端同步。
// 本期只做声明与下发接口，数据面暂不转发内网流量。
func (a *Agent) SetAllowLAN(allow bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.Mesh.AllowLAN == allow {
		return nil
	}
	prev := a.cfg.Mesh.AllowLAN
	a.cfg.Mesh.AllowLAN = allow
	if err := config.Save(a.cfgPath, a.cfg); err != nil {
		a.cfg.Mesh.AllowLAN = prev
		return err
	}
	a.log.Info("局域网访问声明已更新", "allow_lan", allow)
	a.trigger()
	return nil
}

// Snapshot 汇总连接状态与规则状态，供客户端控制台轮询。
func (a *Agent) Snapshot() Status {
	a.mu.Lock()
	defer a.mu.Unlock()

	st := Status{
		Version:     a.version,
		Node:        a.cfg.Node,
		Server:      a.cfg.Server,
		Dashboard:   a.cfg.Dashboard,
		HasAccess:   a.joinSecret != "",
		Connected:   a.up,
		Error:       a.lastErr,
		NodeID:      a.self.NodeID,
		OverlayIP:   a.self.OverlayIP,
		Path:        a.self.Path,
		JoinPending: a.joinAsked,
		JoinMessage: a.joinMsg,
		Rules:       make([]RuleStatus, 0, len(a.cfg.Publish.Rules)),
		Peers:       append([]proto.PeerNode(nil), a.peers...),
	}
	if st.Peers == nil {
		st.Peers = []proto.PeerNode{}
	}
	if a.mesh != nil {
		ms := a.mesh.Status()
		st.Mesh = &ms
	}
	st.MeshEnabled = a.cfg.Mesh.Enabled
	st.MeshAllowLAN = a.cfg.Mesh.AllowLAN
	if a.up {
		st.ConnectedSeconds = int64(time.Since(a.since).Seconds())
	}

	for _, spec := range a.cfg.Publish.Rules {
		view := RuleStatus{
			Name:          spec.Name,
			Proto:         spec.Proto,
			Listen:        spec.Listen,
			Target:        spec.Target,
			State:         proto.RulePending,
			Message:       "未连接服务端",
			Visibility:    spec.VisibilityMode(),
			VisibleTo:     append([]string(nil), spec.VisibleTo...),
			BandwidthMbps: spec.BandwidthMbps,
			MaxConns:      spec.MaxConns,
		}
		if a.up {
			view.Message = "等待服务端确认"
		}
		for _, rs := range a.statuses {
			if rs.Name == spec.Name {
				view.State = rs.State
				view.Message = rs.Message
				break
			}
		}
		st.Rules = append(st.Rules, view)
	}
	return st
}
