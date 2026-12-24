// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package mesh

import (
	"encoding/binary"
	"net"

	"mtun/pkg/proto"
)

// parsedPacket 是从 IP 包里抽出的路由与过滤所需字段。
type parsedPacket struct {
	dst   net.IP
	proto uint8
	l4    []byte
}

// parseIPPacket 解析 IPv4/IPv6 头；扩展头不做处理，只在 TCP/UDP 时返回 l4。
func parseIPPacket(pkt []byte) (parsedPacket, bool) {
	if len(pkt) < 20 {
		return parsedPacket{}, false
	}
	switch pkt[0] >> 4 {
	case 4:
		ihl := int(pkt[0]&0x0f) * 4
		if ihl < 20 || len(pkt) < ihl {
			return parsedPacket{}, false
		}
		p := parsedPacket{
			dst:   net.IP(append([]byte(nil), pkt[16:20]...)),
			proto: pkt[9],
		}
		if len(pkt) > ihl {
			p.l4 = pkt[ihl:]
		}
		return p, true
	case 6:
		if len(pkt) < 40 {
			return parsedPacket{}, false
		}
		p := parsedPacket{
			dst:   net.IP(append([]byte(nil), pkt[24:40]...)),
			proto: pkt[6],
		}
		if len(pkt) > 40 {
			p.l4 = pkt[40:]
		}
		return p, true
	default:
		return parsedPacket{}, false
	}
}

// destIP 返回 IP 包的目标地址，供虚拟网卡出方向查路由。
func destIP(pkt []byte) net.IP {
	p, ok := parseIPPacket(pkt)
	if !ok {
		return nil
	}
	return p.dst
}

// inboundPort 返回 TCP/UDP 的目标端口；ICMP 等无端口的协议返回 false。
func inboundPort(p parsedPacket) (int, bool) {
	if p.proto != 6 && p.proto != 17 {
		return 0, false
	}
	if len(p.l4) < 4 {
		return 0, false
	}
	return int(binary.BigEndian.Uint16(p.l4[2:4])), true
}

// AllowInbound 判断来自 srcNode 的 IP 包是否允许写入本机虚拟网卡。
//
// 规则顺序：目标必须就是本节点虚拟 IP（本期不转发内网，AllowLAN 只是配置接口）→
// 来源节点是否在允许列表 → 端口是否命中区间 → 目标是否落在允许网段内。
func AllowInbound(policy proto.MeshPolicy, selfIP net.IP, srcNode string, pkt []byte) bool {
	p, ok := parseIPPacket(pkt)
	if !ok || p.dst == nil {
		return false
	}
	if selfIP != nil && !p.dst.Equal(selfIP) {
		return false
	}
	if len(policy.AllowNodes) > 0 && !containsString(policy.AllowNodes, srcNode) {
		return false
	}
	if len(policy.AllowPorts) > 0 {
		port, ok := inboundPort(p)
		if !ok {
			return false
		}
		matched := false
		for _, r := range policy.AllowPorts {
			if r.Contains(port) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(policy.AllowCIDRs) > 0 {
		matched := false
		for _, c := range policy.AllowCIDRs {
			if _, ipnet, err := net.ParseCIDR(c); err == nil && ipnet.Contains(p.dst) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}
