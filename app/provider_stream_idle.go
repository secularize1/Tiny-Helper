package main

import (
	"errors"
	"io"
	"sync/atomic"
	"time"
)

// A response budget governs the overall generation deadline. Independently,
// stop a genuinely stalled SSE connection after five minutes of blocked
// reading with no data. Model prefill before headers and non-streamed JSON
// retain their existing total deadlines. No timeout runs while local code
// processes a delivered frame.
const providerStreamIdleTimeout = 5 * time.Minute
const providerResponsesTailTimeout = 2 * time.Second

var errProviderStreamIdle = errors.New("模型流式连接长时间无数据，已停止本次请求；已接收的回答保留，未完成的工具未执行")
var errProviderTerminalTail = errors.New("模型已发送终止事件，等待流尾结束超时")

type providerStreamBody struct {
	io.ReadCloser
	idle         time.Duration
	tailDeadline time.Time
	lastByte     byte
	timedOut     error
}

// Responses sends a typed terminal event, not necessarily [DONE]. Allow a
// bounded tail to validate any already arriving footer; never wait indefinitely
// for a gateway to close a stream that has actually finished.
func (b *providerStreamBody) terminalReceived() {
	if b.tailDeadline.IsZero() {
		b.tailDeadline = time.Now().Add(providerResponsesTailTimeout)
	}
}

func (b *providerStreamBody) endedLine() bool { return b.lastByte == '\n' }

func (b *providerStreamBody) Read(p []byte) (int, error) {
	if b.timedOut != nil {
		return 0, b.timedOut
	}
	timeout, failure := b.idle, errProviderStreamIdle
	if !b.tailDeadline.IsZero() {
		timeout, failure = time.Until(b.tailDeadline), errProviderTerminalTail
	}
	if timeout <= 0 {
		b.timedOut = failure
		_ = b.ReadCloser.Close()
		return 0, failure
	}
	// Only this read may win the timer. A stale callback cannot close a
	// subsequent healthy read. net/http response Body supports concurrent
	// Close and Read, and closing it wakes the blocked provider read.
	var state atomic.Int32 // 0 pending, 1 read returned, 2 timeout
	timer := time.AfterFunc(timeout, func() {
		if state.CompareAndSwap(0, 2) {
			_ = b.ReadCloser.Close()
		}
	})
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.lastByte = p[n-1]
	}
	if state.CompareAndSwap(0, 1) {
		timer.Stop()
		return n, err
	}
	b.timedOut = failure
	return n, failure
}
