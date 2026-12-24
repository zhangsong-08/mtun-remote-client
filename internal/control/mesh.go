// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package control

import (
	"fmt"
	"strings"

	"mtun/pkg/proto"
)

// MeshOptions 是服务端组网参数：启用开关、虚拟网段、UDP 中继地址与注册令牌。
type MeshOptions struct {
	Enabled    bool
	CIDR       string
	MTU        int
	RelayAddr  string
	RelayToken string
}

// SetMesh 设置组网参数；应在开始处理连接前调用一次。
func (s *Server) SetMesh(opt MeshOptions) {
	s.meshMu.Lock()
	s.mesh = opt
	s.meshMu.Unlock()
}

// MeshEnabled 返回组网是否启用。
func (s *Server) MeshEnabled() bool {
	s.meshMu.RLock()
	defer s.meshMu.RUnlock()
	return s.mesh.Enabled
}

// SetMeshEnabled 运行时开关组网，并把新的开关状态立即下发给所有在线节点。
// 关闭后客户端会释放虚拟网卡；端口转发与面板功能不受影响。
func (s *Server) SetMeshEnabled(enabled bool) {
	s.meshMu.Lock()
	changed := s.mesh.Enabled != enabled
	s.mesh.Enabled = enabled
	s.meshMu.Unlock()
	if !changed {
		return
	}
	s.log.Info("组网开关已切换", "enabled", enabled)
	s.broadcastNet()
}

func (s *Server) meshOptions() MeshOptions {
	s.meshMu.RLock()
	defer s.meshMu.RUnlock()
	return s.mesh
}

// netConfigFor 生成下发给单个节点的组网配置。
func (s *Server) netConfigFor(nodeID string) proto.NetConfig {
	opt := s.meshOptions()
	n, ok := s.reg.Get(nodeID)
	if !ok {
		return proto.NetConfig{Enabled: false}
	}
	peers := s.reg.MeshPeersFor(nodeID)
	if s.policy != nil {
		for i := range peers {
			peers[i].AllowLAN = s.policy.Get(peers[i].NodeID).AllowLAN
		}
	}
	cfg := proto.NetConfig{
		Enabled:    opt.Enabled,
		SelfIP:     n.OverlayIP,
		CIDR:       opt.CIDR,
		MTU:        opt.MTU,
		RelayAddr:  opt.RelayAddr,
		RelayToken: opt.RelayToken,
		Peers:      peers,
	}
	if s.policy != nil {
		cfg.Policy = s.policy.Get(nodeID)
	}
	return cfg
}

// pushNet 向单个节点下发组网配置。
func (s *Server) pushNet(nodeID string) {
	cc := s.connFor(nodeID)
	if cc == nil {
		return
	}
	if err := cc.send(proto.TypeNet, s.netConfigFor(nodeID)); err != nil {
		s.log.Warn("下发组网配置失败", "node", nodeID, "err", err)
	}
}

// broadcastNet 向所有在线节点重新下发组网配置（节点上线/离线或策略变化时）。
func (s *Server) broadcastNet() {
	s.mu.Lock()
	targets := make(map[string]*clientConn, len(s.conns))
	for id, cc := range s.conns {
		targets[id] = cc
	}
	s.mu.Unlock()
	for id, cc := range targets {
		if err := cc.send(proto.TypeNet, s.netConfigFor(id)); err != nil {
			s.log.Debug("下发组网配置失败", "node", id, "err", err)
		}
	}
}

// MeshPolicies 返回全部节点的组网访问策略，供面板展示。
func (s *Server) MeshPolicies() map[string]proto.MeshPolicy {
	if s.policy == nil {
		return map[string]proto.MeshPolicy{}
	}
	return s.policy.All()
}

// MeshPolicyOf 返回单个节点的组网策略。
func (s *Server) MeshPolicyOf(nodeID string) proto.MeshPolicy {
	if s.policy == nil {
		return proto.MeshPolicy{}
	}
	return s.policy.Get(nodeID)
}

// SetMeshPolicy 保存节点组网策略并立即下发，同时刷新其他节点的对端视图。
func (s *Server) SetMeshPolicy(nodeID string, p proto.MeshPolicy) error {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return fmt.Errorf("缺少节点 ID")
	}
	if _, ok := s.reg.Get(nodeID); !ok {
		return fmt.Errorf("节点 %s 不存在", nodeID)
	}
	if s.policy == nil {
		return fmt.Errorf("组网策略未初始化")
	}
	// 局域网开关由客户端在注册时声明，管理员在此只编辑允许的节点/网段/端口。
	p.AllowLAN = s.policy.Get(nodeID).AllowLAN
	if err := s.policy.Set(nodeID, p); err != nil {
		return err
	}
	s.pushNet(nodeID)
	s.broadcastNet()
	return nil
}
