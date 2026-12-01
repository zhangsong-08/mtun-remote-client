// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package tunnel

import (
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"

	"mtun/internal/access"
	"mtun/internal/netx"
	"mtun/pkg/proto"
)

// Manager 在服务端为每个客户端的每条规则监听公网端口。
// 外部连接到来时通过该客户端自己的 yamux 会话开一条数据流。
type Manager struct {
	log       *slog.Logger
	mu        sync.Mutex
	nodes     map[string]*node
	banned    map[string]banEntry
	portRange [2]int // [low, high]，0 表示不限制

	usageMu sync.Mutex
	usage   map[string]*nodeUsage

	trafficMu   sync.Mutex
	trafficPath string
	trafficStop chan struct{}

	now func() time.Time // 可注入时钟，便于测试；默认 time.Now

	policyMu sync.Mutex
	policy   func(string) access.Policy

	limitersMu sync.Mutex
	limiters   map[string]*tokenBucket
	// ruleLimiters 是规则级共享限速器，key = 节点 ID + "\x00" + 规则名。
	ruleLimiters map[string]*tokenBucket

	// sessions 是当前活跃的外部连接注册表，供管理面板实时展示与断开。
	sessionMu  sync.Mutex
	sessions   map[string]*sessionEntry
	sessionSeq uint64

	// history 是流量趋势的环形采样缓冲，historyStop 用于停止后台采样。
	historyMu   sync.Mutex
	history     map[string]*usageHistory
	historyStop chan struct{}

	// reservedPorts 是服务端本地发布规则占用的端口，自动分配时避开。
	reservedPorts map[int]struct{}
}

// banEntry 记录封禁状态，Permanent 为 true 时忽略 Until。
type banEntry struct {
	until     time.Time
	permanent bool
}

func (b banEntry) active(now time.Time) bool {
	return b.permanent || now.Before(b.until)
}

type node struct {
	id    string
	mgr   *Manager
	sess  *yamux.Session
	rules map[string]*rule
	specs []proto.PublishRule
}

type rule struct {
	spec  proto.PublishRule
	ln    net.Listener
	state string
	msg   string

	// 规则级限速与并发上限用原子量读取：策略热更新无需重建监听，
	// 也避免转发路径与 reconcile 读写 spec 竞争。
	bandwidthMbps atomic.Int64
	maxConns      atomic.Int64
	active        atomic.Int64
}

func NewManager(log *slog.Logger, portRange string) *Manager {
	m := &Manager{
		log:           log,
		nodes:         map[string]*node{},
		banned:        map[string]banEntry{},
		usage:         map[string]*nodeUsage{},
		limiters:      map[string]*tokenBucket{},
		ruleLimiters:  map[string]*tokenBucket{},
		sessions:      map[string]*sessionEntry{},
		history:       map[string]*usageHistory{},
		reservedPorts: map[int]struct{}{},
		now:           time.Now,
	}
	if lo, hi, err := parsePortRange(portRange); err == nil {
		m.portRange = [2]int{lo, hi}
	}
	m.historyStop = make(chan struct{})
	go m.historyLoop(m.historyStop)
	return m
}

// parsePortRange 解析 "10010-20000" 格式的端口范围（自动分配段）。
func parsePortRange(s string) (int, int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0, nil
	}
	parts := strings.SplitN(s, "-", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("port_range 格式应为 low-high，例如 10010-20000")
	}
	lo, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil {
		return 0, 0, fmt.Errorf("port_range 下限非法: %w", err)
	}
	hi, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return 0, 0, fmt.Errorf("port_range 上限非法: %w", err)
	}
	if lo <= 0 || hi > 65535 || lo > hi {
		return 0, 0, fmt.Errorf("port_range %d-%d 非法", lo, hi)
	}
	return lo, hi, nil
}

// validateRules 检查客户端上报的规则协议、上限与跨节点端口冲突。
// 显式端口（Listen>0）允许 10000-65535 任意值，不受自动分配段限制；
// Listen==0 表示留待服务端自动分配，跳过冲突校验（分配阶段另行处理）。
func (m *Manager) validateRules(newNodeID string, specs []proto.PublishRule) error {
	// 0. 协议校验：服务端权威，防止旧版/伪造客户端提交 UDP 后被当作 TCP 静默运行。
	for _, s := range specs {
		switch s.Proto {
		case "", "tcp", "http":
		default:
			return fmt.Errorf("规则 %q 协议 %q 暂不支持（仅 TCP/HTTP，UDP 转发尚未实现）", s.Name, s.Proto)
		}
	}
	// 0.1 规则级限速与并发上限：负数无意义，直接拒绝。
	for _, s := range specs {
		if s.BandwidthMbps < 0 {
			return fmt.Errorf("规则 %q 带宽上限不能为负数", s.Name)
		}
		if s.MaxConns < 0 {
			return fmt.Errorf("规则 %q 并发上限不能为负数", s.Name)
		}
	}
	// 1. 跨节点端口冲突检测（跳过自己）
	for id, n := range m.nodes {
		if id == newNodeID {
			continue
		}
		for _, existing := range n.specs {
			if existing.Listen == 0 {
				continue
			}
			for _, incoming := range specs {
				if incoming.Listen == 0 {
					continue
				}
				if existing.Listen == incoming.Listen {
					return fmt.Errorf("公网端口 %d 已被节点 %s 的规则 %q 占用",
						incoming.Listen, id, existing.Name)
				}
			}
		}
	}
	return nil
}

// Kick 强制断开节点当前会话，并在 banFor 时间内拒绝其重新注册。
func (m *Manager) Kick(id string, banFor time.Duration) error {
	m.mu.Lock()
	n, ok := m.nodes[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("节点 %s 不在线", id)
	}
	n.closeRules()
	sess := n.sess
	delete(m.nodes, id)
	if banFor > 0 {
		m.banned[id] = banEntry{until: time.Now().Add(banFor)}
	}
	m.mu.Unlock()

	if sess != nil {
		_ = sess.Close()
	}
	m.log.Warn("node kicked", "node", id, "ban", banFor.String())
	return nil
}

// SetBan 设置节点封禁状态；permanent 为 true 时 until 被忽略。
func (m *Manager) SetBan(id string, until time.Time, permanent bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.banned[id] = banEntry{until: until, permanent: permanent}
}

// Unban 清除节点封禁状态。
func (m *Manager) Unban(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.banned, id)
}

// BanState 返回节点封禁状态。
func (m *Manager) BanState(id string) (until time.Time, permanent, banned bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.banned[id]
	if !ok {
		return time.Time{}, false, false
	}
	if !b.active(time.Now()) {
		delete(m.banned, id)
		return time.Time{}, false, false
	}
	return b.until, b.permanent, true
}

// Banned 返回节点是否处于封禁期。
func (m *Manager) Banned(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.banned[id]
	if !ok {
		return false
	}
	if !b.active(time.Now()) {
		delete(m.banned, id)
		return false
	}
	return true
}

// Register 绑定节点会话并按新规则列表调整监听，返回该节点自己的规则状态。
// 校验失败会返回 error，此时节点不会生效。
func (m *Manager) Register(id string, sess *yamux.Session, specs []proto.PublishRule) ([]proto.RuleStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	specs = append([]proto.PublishRule(nil), specs...)
	if err := m.validateRules(id, specs); err != nil {
		return nil, err
	}
	if _, err := m.allocatePortsLocked(specs); err != nil {
		return nil, err
	}

	n, ok := m.nodes[id]
	if !ok {
		n = &node{id: id, mgr: m, rules: map[string]*rule{}}
		m.nodes[id] = n
	} else if n.sess != sess {
		n.closeRules()
	}
	n.sess = sess
	n.specs = append([]proto.PublishRule(nil), specs...)
	n.reconcile()
	return n.statuses(), nil
}

// Statuses 返回节点当前的规则状态（心跳时回包用）。
func (m *Manager) Statuses(id string) []proto.RuleStatus {
	m.mu.Lock()
	defer m.mu.Unlock()

	n, ok := m.nodes[id]
	if !ok {
		return nil
	}
	return n.statuses()
}

// SetVisibility 更新在线节点某条规则的可见范围（服务端管理员操作）。
// 只影响对其他客户端的展示，不会重启公网端口监听。
func (m *Manager) SetVisibility(id, name, visibility string, visibleTo []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	n, ok := m.nodes[id]
	if !ok {
		return fmt.Errorf("节点 %s 不在线", id)
	}
	for i := range n.specs {
		if n.specs[i].Name != name {
			continue
		}
		n.specs[i].Visibility = visibility
		n.specs[i].VisibleTo = append([]string(nil), visibleTo...)
		if r, ok := n.rules[name]; ok {
			r.spec.Visibility = visibility
			r.spec.VisibleTo = append([]string(nil), visibleTo...)
		}
		return nil
	}
	return fmt.Errorf("节点 %s 没有规则 %q", id, name)
}

// ApplyRules 用新的完整规则列表替换在线节点的监听配置。
func (m *Manager) ApplyRules(id string, specs []proto.PublishRule) ([]proto.RuleStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	n, ok := m.nodes[id]
	if !ok {
		return nil, fmt.Errorf("节点 %s 不在线", id)
	}
	specs = append([]proto.PublishRule(nil), specs...)
	if err := m.validateRules(id, specs); err != nil {
		return nil, err
	}
	if _, err := m.allocatePortsLocked(specs); err != nil {
		return nil, err
	}
	n.specs = append([]proto.PublishRule(nil), specs...)
	n.reconcile()
	return n.statuses(), nil
}

// RuleSpecs 返回在线节点当前的规则列表副本。
func (m *Manager) RuleSpecs(id string) []proto.PublishRule {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, ok := m.nodes[id]
	if !ok {
		return nil
	}
	return append([]proto.PublishRule(nil), n.specs...)
}

// DropConflicts 关闭 owners 中任一节点上与 incoming 端口冲突的规则监听。
// 用于「同一接入密码换设备」：新设备接管公网端口，原设备保持连接不踢下线。
// 返回被关闭的规则数量。
func (m *Manager) DropConflicts(owners []string, incoming []proto.PublishRule) int {
	if len(owners) == 0 || len(incoming) == 0 {
		return 0
	}
	want := make(map[int]struct{}, len(incoming))
	for _, r := range incoming {
		want[r.Listen] = struct{}{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	dropped := 0
	for _, owner := range owners {
		n, ok := m.nodes[owner]
		if !ok {
			continue
		}
		for name, r := range n.rules {
			if _, hit := want[r.spec.Listen]; !hit {
				continue
			}
			if r.ln != nil {
				_ = r.ln.Close()
			}
			delete(n.rules, name)
			dropped++
		}
		kept := make([]proto.PublishRule, 0, len(n.specs))
		for _, sp := range n.specs {
			if _, hit := want[sp.Listen]; hit {
				continue
			}
			kept = append(kept, sp)
		}
		n.specs = kept
	}
	return dropped
}

// Remove 只在会话仍是当前会话时清理，避免旧连接误删新连接。
func (m *Manager) Remove(id string, sess *yamux.Session) {
	m.mu.Lock()
	defer m.mu.Unlock()

	n, ok := m.nodes[id]
	if !ok || n.sess != sess {
		return
	}
	n.closeRules()
	delete(m.nodes, id)
}

// getUsage 返回节点用量记录，不存在则创建。不持有 Manager.mu，转发路径可安全调用。
func (m *Manager) getUsage(id string) *nodeUsage {
	m.usageMu.Lock()
	defer m.usageMu.Unlock()
	u, ok := m.usage[id]
	if !ok {
		u = &nodeUsage{}
		m.usage[id] = u
	}
	return u
}

// addUsage 给节点累计 n 字节（转发路径调用，线程安全）。
func (m *Manager) addUsage(id string, n int64, now time.Time) {
	if n == 0 {
		return
	}
	m.getUsage(id).add(n, now)
}

// Usage 返回节点当前用量快照；节点从未产生流量时返回对应周期归零的快照。
func (m *Manager) Usage(id string) UsageSnapshot {
	return m.getUsage(id).snapshot(id, m.now())
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, n := range m.nodes {
		n.closeRules()
		delete(m.nodes, id)
	}
	if m.trafficStop != nil {
		close(m.trafficStop)
		m.trafficStop = nil
	}
	if m.historyStop != nil {
		close(m.historyStop)
		m.historyStop = nil
	}
	_ = m.SaveTraffic()
}

func (n *node) reconcile() {
	keep := make(map[string]bool, len(n.specs))
	for _, spec := range n.specs {
		keep[spec.Name] = true
		if r, ok := n.rules[spec.Name]; ok && sameEndpoint(r.spec, spec) {
			// 可见范围与限速/并发上限不影响监听，只同步给状态展示与转发路径。
			r.spec.Visibility = spec.Visibility
			r.spec.VisibleTo = append([]string(nil), spec.VisibleTo...)
			r.spec.BandwidthMbps = spec.BandwidthMbps
			r.spec.MaxConns = spec.MaxConns
			r.bandwidthMbps.Store(int64(spec.BandwidthMbps))
			r.maxConns.Store(int64(spec.MaxConns))
			continue
		}
		if r, ok := n.rules[spec.Name]; ok {
			r.close()
			delete(n.rules, spec.Name)
		}
		n.rules[spec.Name] = n.start(spec)
	}
	for name, r := range n.rules {
		if !keep[name] {
			r.close()
			delete(n.rules, name)
		}
	}
}

// sameEndpoint 判断两条规则是否需要重建监听（可见范围不属于监听参数）。
func sameEndpoint(a, b proto.PublishRule) bool {
	return a.Name == b.Name && a.Proto == b.Proto && a.Listen == b.Listen && a.Target == b.Target
}

func (n *node) start(spec proto.PublishRule) *rule {
	r := &rule{spec: spec, state: proto.RuleActive}
	r.bandwidthMbps.Store(int64(spec.BandwidthMbps))
	r.maxConns.Store(int64(spec.MaxConns))
	addr := fmt.Sprintf("0.0.0.0:%d", spec.Listen)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		r.state = proto.RuleError
		r.msg = err.Error()
		return r
	}
	r.ln = ln
	go n.serve(r)
	return r
}

func (n *node) serve(r *rule) {
	for {
		conn, err := r.ln.Accept()
		if err != nil {
			return
		}
		go n.forward(r, conn)
	}
}

func (n *node) forward(r *rule, conn net.Conn) {
	defer conn.Close()

	var policy access.Policy
	if n.mgr != nil {
		policy = n.mgr.policyOf(n.id)
		// 服务端强制配额：超限则拒绝新连接（不打开 yamux 流）。已建立连接不受影响。
		if QuotaExceeded(n.mgr.Usage(n.id), policy) {
			n.mgr.log.Info("拒绝新连接：节点流量配额超限", "node", n.id, "rule", r.spec.Name)
			return
		}
	}

	// 规则级并发上限：达到上限直接拒绝新连接，避免把压力透传到客户端。
	if mc := r.maxConns.Load(); mc > 0 {
		if r.active.Add(1) > mc {
			r.active.Add(-1)
			if n.mgr != nil {
				n.mgr.log.Info("拒绝新连接：规则并发已达上限", "node", n.id, "rule", r.spec.Name, "limit", mc)
			}
			return
		}
		defer r.active.Add(-1)
	}

	// 登记到会话注册表，面板可实时查看并主动断开；连接结束（含断开）时自动注销。
	sessionID := n.mgr.addSession(n.id, r.spec.Name, conn)
	if sessionID != "" {
		defer n.mgr.removeSession(sessionID)
	}

	stream, err := n.sess.OpenStream()
	if err != nil {
		return
	}
	defer stream.Close()

	if err := proto.WriteStreamHeader(stream, proto.StreamHeader{Rule: r.spec.Name}); err != nil {
		return
	}
	// 节点级与规则级共享带宽限速：均未配置时走原直 copy 路径。
	netx.SpliceCountedLimited(conn, stream, func(c int64) {
		n.mgr.addUsage(n.id, c, n.mgr.now())
		n.mgr.addSessionBytes(sessionID, c)
	}, n.forwardLimiter(policy, r))
}

// forwardLimiter 组合节点级与规则级限速器；两者都未配置时返回 nil（不限速）。
func (n *node) forwardLimiter(policy access.Policy, r *rule) netx.RateLimiter {
	if n.mgr == nil {
		return nil
	}
	var nodeLim netx.RateLimiter
	if policy.BandwidthMbps > 0 {
		nodeLim = n.mgr.limiterFor(n.id, policy.BandwidthMbps)
	}
	var ruleLim netx.RateLimiter
	if mbps := int(r.bandwidthMbps.Load()); mbps > 0 {
		ruleLim = n.mgr.ruleLimiterFor(n.id, r.spec.Name, mbps)
	}
	switch {
	case nodeLim != nil && ruleLim != nil:
		return combinedLimiter{a: nodeLim, b: ruleLim}
	case ruleLim != nil:
		return ruleLim
	default:
		return nodeLim
	}
}

func (n *node) statuses() []proto.RuleStatus {
	out := make([]proto.RuleStatus, 0, len(n.specs))
	for _, spec := range n.specs {
		st := proto.RuleStatus{
			Name:          spec.Name,
			Proto:         spec.Proto,
			Listen:        spec.Listen,
			Target:        spec.Target,
			State:         proto.RuleError,
			Visibility:    spec.VisibilityMode(),
			VisibleTo:     append([]string(nil), spec.VisibleTo...),
			BandwidthMbps: spec.BandwidthMbps,
			MaxConns:      spec.MaxConns,
		}
		if r, ok := n.rules[spec.Name]; ok {
			st.State = r.state
			st.Message = r.msg
		}
		out = append(out, st)
	}
	return out
}

func (n *node) closeRules() {
	for name, r := range n.rules {
		r.close()
		delete(n.rules, name)
	}
}

func (r *rule) close() {
	if r.ln != nil {
		_ = r.ln.Close()
		r.ln = nil
	}
}
