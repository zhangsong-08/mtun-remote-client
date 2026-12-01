// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package netx

import (
	"io"
	"net"
	"sync/atomic"
	"testing"
)

func TestSpliceCounted(t *testing.T) {
	a1, a2 := net.Pipe()
	b1, b2 := net.Pipe()

	var total int64
	spliceDone := make(chan struct{})
	go func() {
		SpliceCounted(a1, b1, func(n int64) { atomic.AddInt64(&total, n) })
		close(spliceDone)
	}()

	// 方向 1：b2 写入 100 字节，经 b1->a1，由 a2 读出。
	go func() {
		buf := make([]byte, 100)
		_, _ = b2.Write(buf)
	}()
	if _, err := io.ReadFull(a2, make([]byte, 100)); err != nil {
		t.Fatalf("读 a2 失败: %v", err)
	}

	// 方向 2：a2 写入 50 字节，经 a1->b1，由 b2 读出。
	go func() {
		buf := make([]byte, 50)
		_, _ = a2.Write(buf)
	}()
	if _, err := io.ReadFull(b2, make([]byte, 50)); err != nil {
		t.Fatalf("读 b2 失败: %v", err)
	}

	_ = a2.Close()
	_ = b2.Close()
	<-spliceDone

	if got := atomic.LoadInt64(&total); got != 150 {
		t.Fatalf("双向计数合计应为 150，实际 %d", got)
	}
}

func TestSpliceCountedNilCallback(t *testing.T) {
	a1, a2 := net.Pipe()
	b1, b2 := net.Pipe()

	done := make(chan struct{})
	go func() {
		SpliceCounted(a1, b1, nil)
		close(done)
	}()
	go func() {
		_, _ = b2.Write(make([]byte, 32))
	}()
	if _, err := io.ReadFull(a2, make([]byte, 32)); err != nil {
		t.Fatalf("nil 回调下复制失败: %v", err)
	}
	_ = a2.Close()
	_ = b2.Close()
	<-done
}
