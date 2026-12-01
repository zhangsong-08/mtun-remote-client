// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package netx

import (
	"io"
	"net"
	"time"
)

// RateLimiter 是转发数据路径可选的限速器。Take(n) 返回写入 n 字节前需等待的时长；
// 返回 0 表示无需等待。可能被多个 goroutine 并发调用，实现需线程安全。
type RateLimiter interface {
	Take(n int) time.Duration
}

// limitedCountingWriter 包装一个 writer：写入前先向限速器申请令牌（limiter 为空则不限速），
// 写入后把字节数回调给 onBytes。onBytes 可能被多个 goroutine 并发调用，需线程安全。
type limitedCountingWriter struct {
	w       io.Writer
	limiter RateLimiter
	onBytes func(int64)
}

func (c *limitedCountingWriter) Write(p []byte) (int, error) {
	if c.limiter != nil {
		if d := c.limiter.Take(len(p)); d > 0 {
			time.Sleep(d)
		}
	}
	n, err := c.w.Write(p)
	if n > 0 && c.onBytes != nil {
		c.onBytes(int64(n))
	}
	return n, err
}

// Splice 双向复制两条连接的数据，任一方向结束后关闭双方。
//
// yamux 流不支持 CloseWrite，因此对端以 Close 作为 EOF 信号；
// 这样外部连接断开时不会留下半开的数据流。
func Splice(a, b net.Conn) {
	SpliceCounted(a, b, nil)
}

// SpliceCounted 同 Splice，但会把两个方向实际复制的字节数通过 onBytes 回调上报。
// 回调会从两个复制 goroutine 并发触发，必须线程安全。
func SpliceCounted(a, b net.Conn, onBytes func(int64)) {
	SpliceCountedLimited(a, b, onBytes, nil)
}

// SpliceCountedLimited 同 SpliceCounted，并在 limiter 非空时按令牌桶限速写入。
func SpliceCountedLimited(a, b net.Conn, onBytes func(int64), limiter RateLimiter) {
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(&limitedCountingWriter{w: a, limiter: limiter, onBytes: onBytes}, b)
		signalEOF(a)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(&limitedCountingWriter{w: b, limiter: limiter, onBytes: onBytes}, a)
		signalEOF(b)
		done <- struct{}{}
	}()
	<-done
	<-done
	_ = a.Close()
	_ = b.Close()
}

func signalEOF(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	_ = c.Close()
}
