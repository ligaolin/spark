package sshlib

import (
	"errors"
	"time"
)

// KeepAliveLoop periodically invokes probe() to keep the connection alive
// and detect dead connections. It stops when stop is closed, or when probe
// fails maxFailures times in a row (in which case onDead is called once).
//
// For SSH use client.SendRequest("keepalive@openssh.com", true, nil) as probe
// (a "failure" reply means the server is alive but does not implement the
// extension, which is not counted as a failure). For FTP use conn.NoOp().
func KeepAliveLoop(
	stop <-chan struct{},
	probe func() error,
	interval time.Duration,
	replyTimeout time.Duration,
	maxFailures int,
	onDead func(),
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	failures := 0
	// pending 保存尚未返回的探针：probe（如 ssh SendRequest）不支持取消，
	// 网络假死时旧探针会一直阻塞，因此同一时刻最多只允许一个在途探针，
	// 避免每次 tick 都新起 goroutine 叠加泄漏。
	var pending chan error
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		if pending == nil {
			ch := make(chan error, 1)
			pending = ch
			go func() { ch <- probe() }()
		}
		timer := time.NewTimer(replyTimeout)
		var err error
		select {
		case err = <-pending:
			pending = nil
		case <-timer.C:
			err = errors.New("keepalive reply timeout")
		case <-stop:
			timer.Stop()
			return
		}
		timer.Stop()
		if err != nil {
			failures++
			if failures >= maxFailures {
				if onDead != nil {
					onDead()
				}
				return
			}
		} else {
			failures = 0
		}
	}
}
