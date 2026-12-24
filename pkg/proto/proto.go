// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package proto

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
)

const (
	TypeRegister  = "register"
	TypeHeartbeat = "heartbeat"
	TypeStatus    = "status"
	TypeError     = "error"
	// TypePeers 由服务端推送给客户端：其他节点及其对本节点可见的规则。
	TypePeers = "peers"
	// TypeAclUpdate 由服务端下发给规则所属客户端：修改某条规则的可见范围。
	TypeAclUpdate = "acl_update"
	// TypeRulesSync 由服务端下发给规则所属客户端：服务端增删改后的完整规则列表。
	TypeRulesSync = "rules_sync"
	// TypeJoinRequest 客户端没有接入密码时发起申请（明文密码不参与握手）。
	TypeJoinRequest = "join_request"
	// TypeJoinPending 服务端已登记申请，等待管理员在面板批准或拒绝。
	TypeJoinPending = "join_pending"
	// TypeJoinDecision 服务端审批结果：同意时附带一次性下发的节点接入密码。
	TypeJoinDecision = "join_decision"
	// TypeNet 服务端下发的组网配置（虚拟 IP、对端公钥、中继地址与访问策略）。
	TypeNet = "net"
	// TypePasswordUpdate 服务端修改了本节点的独立接入密码（或将其清除回默认密码），
	// 客户端保存新密码后立即重连，避免继续用旧密码被握手拒绝。
	TypePasswordUpdate = "password_update"
)

// PasswordUpdate 携带服务端下发的新接入密码明文（控制流本身由 TLS 1.3 保护）。
type PasswordUpdate struct {
	Password string `json:"password"`
	Reason   string `json:"reason,omitempty"`
}

// JoinPending 告知客户端申请已进入服务端待批准队列。
type JoinPending struct {
	RequestID string `json:"request_id"`
	ExpiresAt int64  `json:"expires_at"` // Unix 秒
	Message   string `json:"message,omitempty"`
}

// JoinDecision 是审批结果。Password 仅在同意时出现一次，客户端应立即保存哈希。
type JoinDecision struct {
	Approved bool   `json:"approved"`
	Password string `json:"password,omitempty"`
	Message  string `json:"message,omitempty"`
}

// 规则可见范围。空值与 VisibleAll 等价，兼容旧配置。
const (
	VisibleAll   = "all"   // 所有客户端可见
	VisibleSelf  = "self"  // 仅规则所属客户端可见
	VisibleNodes = "nodes" // 仅 VisibleTo 中列出的节点可见
)

// Error 表示服务端拒绝或错误提示（如节点被临时封禁）。
type Error struct {
	Message string `json:"message"`
}

// 规则状态：由服务端本地监听结果决定，客户端只看到自己的规则。
const (
	RuleActive  = "active"
	RuleError   = "error"
	RulePending = "pending"
)

// Envelope 是控制流上的 JSON 消息封装。控制流本身由 TLS 1.3 保护。
type Envelope struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type Register struct {
	NodeID  string        `json:"node_id"`
	Version string        `json:"version"`
	OS      string        `json:"os,omitempty"`
	Path    string        `json:"path,omitempty"`
	Publish []PublishRule `json:"publish,omitempty"`
	// MeshPubKey 是本机组网公钥（X25519，base64），用于其他节点计算端到端密钥。
	MeshPubKey string `json:"mesh_pubkey,omitempty"`
	// MeshReady 表示本机虚拟网卡已经就绪（否则服务端仍下发配置，但标记为不可达）。
	MeshReady bool `json:"mesh_ready,omitempty"`
	// MeshAllowLAN 是本机声明「是否允许其他节点访问我背后的局域网设备」。
	MeshAllowLAN bool `json:"mesh_allow_lan,omitempty"`
}

type Heartbeat struct {
	NodeID string `json:"node_id"`
	Path   string `json:"path,omitempty"`
	// MeshReady 携带虚拟网卡就绪状态，nil 表示本次不上报（旧版客户端）。
	// 虚拟网卡通常在建连后 1-2 秒才创建成功，因此需要靠心跳把就绪状态补报给服务端。
	MeshReady *bool `json:"mesh_ready,omitempty"`
}

type PublishRule struct {
	Name   string `json:"name" yaml:"name"`
	Proto  string `json:"proto" yaml:"proto"`
	Listen int    `json:"listen" yaml:"listen"`
	Target string `json:"target" yaml:"target"`
	// Visibility 控制哪些其他客户端可以在“网络”中看到这条规则：
	// all（默认）、self（仅自己）、nodes（仅 VisibleTo 中的节点）。
	Visibility string `json:"visibility,omitempty" yaml:"visibility,omitempty"`
	// VisibleTo 仅在 Visibility=nodes 时生效，保存可见该规则的节点 ID。
	VisibleTo []string `json:"visible_to,omitempty" yaml:"visible_to,omitempty"`
	// BandwidthMbps 是这条规则的共享带宽上限（Mbps），0 表示不单独限速。
	BandwidthMbps int `json:"bandwidth_mbps,omitempty" yaml:"bandwidth_mbps,omitempty"`
	// MaxConns 是这条规则允许的最大并发连接数，0 表示不限制。
	MaxConns int `json:"max_conns,omitempty" yaml:"max_conns,omitempty"`
}

// VisibilityMode 把空值归一为 all，避免旧配置出现未知模式。
func (r PublishRule) VisibilityMode() string {
	switch r.Visibility {
	case VisibleSelf, VisibleNodes:
		return r.Visibility
	default:
		return VisibleAll
	}
}

// VisibleToNode 判断某节点能否看到这条规则；规则所有节点自己始终可见。
func (r PublishRule) VisibleToNode(nodeID string, isOwner bool) bool {
	if isOwner {
		return true
	}
	switch r.VisibilityMode() {
	case VisibleSelf:
		return false
	case VisibleNodes:
		for _, id := range r.VisibleTo {
			if id == nodeID {
				return true
			}
		}
		return false
	default:
		return true
	}
}

type RuleStatus struct {
	Name       string   `json:"name"`
	Proto      string   `json:"proto"`
	Listen     int      `json:"listen"`
	Target     string   `json:"target"`
	State      string   `json:"state"`
	Message    string   `json:"message,omitempty"`
	Visibility string   `json:"visibility"`
	VisibleTo  []string `json:"visible_to,omitempty"`
	// BandwidthMbps / MaxConns 回显规则级限速与并发上限（0 表示未设置）。
	BandwidthMbps int `json:"bandwidth_mbps,omitempty"`
	MaxConns      int `json:"max_conns,omitempty"`
}

type SelfInfo struct {
	NodeID    string `json:"node_id"`
	OverlayIP string `json:"overlay_ip"`
	Path      string `json:"path"`
}

// Status 是服务端对单个节点的回执，只包含该节点自身的信息。
type Status struct {
	Self  SelfInfo     `json:"self"`
	Rules []RuleStatus `json:"rules"`
	// JoinPending 表示无密码客户端已受限上线，等待管理员授予转发规则权限。
	JoinPending bool   `json:"join_pending,omitempty"`
	JoinMessage string `json:"join_message,omitempty"`
}

// PeerRule 是共享给其他客户端的规则视图，不包含内网目标。
type PeerRule struct {
	Name   string `json:"name"`
	Proto  string `json:"proto"`
	Listen int    `json:"listen"`
	State  string `json:"state,omitempty"`
}

// PeerNode 是其他客户端在“网络”页看到的节点信息。
type PeerNode struct {
	NodeID    string     `json:"node_id"`
	Version   string     `json:"version,omitempty"`
	OverlayIP string     `json:"overlay_ip"`
	Path      string     `json:"path"`
	Online    bool       `json:"online"`
	Rules     []PeerRule `json:"rules"`
}

// Peers 是服务端按请求者过滤后推送的节点与共享规则。
type Peers struct {
	Nodes []PeerNode `json:"nodes"`
}

// PortRange 是允许访问的端口区间（含两端），From=To 表示单个端口。
type PortRange struct {
	From int `json:"from" yaml:"from"`
	To   int `json:"to" yaml:"to"`
}

// Contains 判断端口是否落在区间内。
func (p PortRange) Contains(port int) bool {
	return port >= p.From && port <= p.To
}

// MeshPolicy 是「谁能访问本节点」的组网访问策略。
// 默认全空表示任何已接入节点都可以访问本节点的虚拟 IP，但不转发内网设备。
type MeshPolicy struct {
	// AllowNodes 为允许访问本节点的源节点 ID；为空表示不限制来源节点。
	AllowNodes []string `json:"allow_nodes,omitempty" yaml:"allow_nodes,omitempty"`
	// AllowCIDRs 为允许访问的目标网段（含本节点虚拟 IP 时自动放行）；为空表示仅本机虚拟 IP。
	AllowCIDRs []string `json:"allow_cidrs,omitempty" yaml:"allow_cidrs,omitempty"`
	// AllowPorts 为允许访问的端口区间；为空表示不限制端口。
	AllowPorts []PortRange `json:"allow_ports,omitempty" yaml:"allow_ports,omitempty"`
	// AllowLAN 表示是否允许其他节点访问本节点背后的局域网设备。
	// 本期只做配置与下发接口，数据面暂不实现转发。
	AllowLAN bool `json:"allow_lan" yaml:"allow_lan"`
	// Subnets 是本节点声明的内网网段，仅用于展示与后续转发规划。
	Subnets []string `json:"subnets,omitempty" yaml:"subnets,omitempty"`
}

// NetPeer 是组网视图里的对端节点。
type NetPeer struct {
	NodeID     string `json:"node_id"`
	OverlayIP  string `json:"overlay_ip"`
	NodePubKey string `json:"node_pubkey"`
	Online     bool   `json:"online"`
	AllowLAN   bool   `json:"allow_lan"`
}

// NetConfig 是服务端下发给单个节点的组网配置。
type NetConfig struct {
	// Enabled 表示服务端是否已为该节点启用组网。
	Enabled bool `json:"enabled"`
	// SelfIP 是本节点在虚拟网段中的地址，CIDR 是整段（如 100.64.0.0/10）。
	SelfIP string `json:"self_ip"`
	CIDR   string `json:"cidr"`
	MTU    int    `json:"mtu"`
	// RelayAddr 是服务端 UDP 中继地址，RelayToken 用于注册校验。
	RelayAddr  string `json:"relay_addr"`
	RelayToken string `json:"relay_token"`
	// Peers 只包含同样具备组网公钥的其他节点。
	Peers  []NetPeer  `json:"peers"`
	Policy MeshPolicy `json:"policy"`
}

// AclUpdate 是服务端要求客户端修改某条规则的可见范围并落盘。
type AclUpdate struct {
	Name       string   `json:"name"`
	Visibility string   `json:"visibility"`
	VisibleTo  []string `json:"visible_to,omitempty"`
}

// RulesSync 是服务端增删改规则后下发的完整列表，客户端据此落盘。
type RulesSync struct {
	Rules []PublishRule `json:"rules"`
}

// StreamHeader 是数据流的前置头，用来告诉客户端该连接命中的规则。
type StreamHeader struct {
	Rule string `json:"rule"`
}

func Send(enc *json.Encoder, kind string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return enc.Encode(Envelope{Type: kind, Payload: raw})
}

func Receive(dec *json.Decoder) (Envelope, error) {
	var env Envelope
	if err := dec.Decode(&env); err != nil {
		return env, err
	}
	if env.Type == "" {
		return env, fmt.Errorf("控制消息缺少 type")
	}
	return env, nil
}

// WriteStreamHeader 写入 4 字节大端长度 + JSON 头，避免 json.Decoder 读穿后续数据。
func WriteStreamHeader(w io.Writer, header StreamHeader) error {
	data, err := json.Marshal(header)
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > 4096 {
		return fmt.Errorf("流头长度非法: %d", len(data))
	}
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], uint32(len(data)))
	if _, err := w.Write(buf[:]); err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func ReadStreamHeader(r io.Reader) (StreamHeader, error) {
	var header StreamHeader
	var buf [4]byte
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		return header, err
	}
	n := binary.BigEndian.Uint32(buf[:])
	if n == 0 || n > 4096 {
		return header, fmt.Errorf("流头长度非法: %d", n)
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(r, data); err != nil {
		return header, err
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return header, err
	}
	if header.Rule == "" {
		return header, fmt.Errorf("流头缺少规则名")
	}
	return header, nil
}
