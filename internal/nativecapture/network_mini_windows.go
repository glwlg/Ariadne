//go:build windows

package nativecapture

import (
	"bufio"
	"context"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"time"

	"github.com/Microsoft/go-winio"
)

// UpdateNetworkMini uses a separate persistent pipe so hiding the mini window
// never waits for an interactive screenshot request or its capture mutex.
func (m *Manager) UpdateNetworkMini(ctx context.Context, state NetworkMiniState) (NetworkMiniReply, error) {
	reply, err := m.dialAndUpdateNetworkMini(ctx, state)
	if err == nil || (ctx != nil && ctx.Err() != nil) {
		return reply, err
	}
	if m.ensureRunningForNetworkMini() {
		return m.dialAndUpdateNetworkMini(ctx, state)
	}
	return reply, err
}

func (m *Manager) closeMiniPipe() {
	m.miniPipeMu.Lock()
	if m.miniConn != nil {
		_ = m.miniConn.Close()
		m.miniConn = nil
	}
	m.miniReader = nil
	m.miniPipeMu.Unlock()
}

func (m *Manager) dialAndUpdateNetworkMini(ctx context.Context, state NetworkMiniState) (NetworkMiniReply, error) {
	raw, err := jsonv2.Marshal(state)
	if err != nil {
		return NetworkMiniReply{}, err
	}
	raw = append(raw, '\n')

	m.miniPipeMu.Lock()
	defer m.miniPipeMu.Unlock()

	pipePath := `\\.\pipe\` + m.pipeName + "-network-mini"
	for attempt := 0; attempt < 2; attempt++ {
		reused := m.miniConn != nil
		if m.miniConn == nil {
			conn, dialErr := winio.DialPipeContext(ctx, pipePath)
			if dialErr != nil {
				return NetworkMiniReply{}, dialErr
			}
			m.miniConn = conn
			m.miniReader = bufio.NewReaderSize(conn, 1024)
		}
		if deadline, ok := ctx.Deadline(); ok {
			if err := m.miniConn.SetDeadline(deadline); err != nil {
				m.resetMiniPipeLocked()
				if reused && attempt == 0 {
					continue
				}
				return NetworkMiniReply{}, err
			}
		}
		if _, err := m.miniConn.Write(raw); err != nil {
			m.resetMiniPipeLocked()
			if reused && attempt == 0 {
				continue
			}
			return NetworkMiniReply{}, err
		}
		line, err := m.miniReader.ReadBytes('\n')
		if err != nil && (!isEOFWithData(err, line)) {
			m.resetMiniPipeLocked()
			if reused && attempt == 0 {
				continue
			}
			return NetworkMiniReply{}, err
		}
		var reply NetworkMiniReply
		if err := jsonv2.Unmarshal(line, &reply); err != nil {
			m.resetMiniPipeLocked()
			return NetworkMiniReply{}, err
		}
		if !reply.OK {
			return reply, fmt.Errorf("原生网络小窗更新失败: %s", reply.Message)
		}
		return reply, nil
	}
	return NetworkMiniReply{}, fmt.Errorf("原生网络小窗通信失败")
}

func (m *Manager) resetMiniPipeLocked() {
	if m.miniConn != nil {
		_ = m.miniConn.Close()
		m.miniConn = nil
	}
	m.miniReader = nil
}

func isEOFWithData(err error, data []byte) bool {
	return err == io.EOF && len(data) > 0
}

func (m *Manager) ensureRunningForNetworkMini() bool {
	if !m.mu.TryLock() {
		return false
	}
	defer m.mu.Unlock()
	if m.closed || m.isCommandAliveLocked() {
		return false
	}
	now := m.now()
	if !m.miniNextRestart.IsZero() && now.Before(m.miniNextRestart) {
		return false
	}
	delay := networkMiniRestartBackoff(m.miniRestartAttempt)
	m.miniRestartAttempt++
	m.miniNextRestart = now.Add(delay)

	start := m.startFn
	if start == nil {
		start = m.startLocked
	}
	if err := start(); err != nil {
		return false
	}
	m.miniRestartAttempt = 0
	m.miniNextRestart = time.Time{}
	return true
}

func (m *Manager) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func networkMiniRestartBackoff(attempt int) time.Duration {
	if attempt <= 0 {
		return time.Second
	}
	shift := min(attempt, 5)
	return min(time.Second<<shift, 30*time.Second)
}
