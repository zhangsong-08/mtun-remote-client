// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package config

import (
	"testing"

	"mtun/pkg/proto"
)

// TR-10.1: ValidateRule 对 Listen=0 返回 nil；对显式越界端口返回错误。
func TestValidateRuleListen(t *testing.T) {
	base := proto.PublishRule{Name: "web", Proto: "tcp", Target: "127.0.0.1:80"}

	if err := ValidateRule(base); err != nil {
		t.Fatalf("Listen=0（留空自动分配）应合法: %v", err)
	}

	ok := base
	ok.Listen = 10000
	if err := ValidateRule(ok); err != nil {
		t.Fatalf("Listen=10000 应合法: %v", err)
	}
	ok.Listen = 65535
	if err := ValidateRule(ok); err != nil {
		t.Fatalf("Listen=65535 应合法: %v", err)
	}

	for _, bad := range []int{9999, 65536, -1} {
		r := base
		r.Listen = bad
		if err := ValidateRule(r); err == nil {
			t.Fatalf("Listen=%d 应被拒绝", bad)
		}
	}
}

// T1：客户端侧同样显式拒绝 UDP，避免静默按 TCP 运行。
func TestValidateRuleProto(t *testing.T) {
	base := proto.PublishRule{Name: "web", Target: "127.0.0.1:80"}
	for _, p := range []string{"", "tcp", "http"} {
		r := base
		r.Proto = p
		if err := ValidateRule(r); err != nil {
			t.Fatalf("协议 %q 应合法: %v", p, err)
		}
	}
	for _, p := range []string{"udp", "UDP", "sctp"} {
		r := base
		r.Proto = p
		if err := ValidateRule(r); err == nil {
			t.Fatalf("协议 %q 应被拒绝", p)
		}
	}
}
