//go:build !windows

package sshlib

import (
	"errors"
	"net"
	"os"
	"strings"
	"time"
)

// dialAgentSocket 连接本地 SSH Agent（Unix-like 平台通过 $SSH_AUTH_SOCK）。
func dialAgentSocket(socket string) (net.Conn, error) {
	if socket == "" {
		socket = strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK"))
	}
	if socket == "" {
		return nil, errors.New("未找到本地 SSH Agent（$SSH_AUTH_SOCK 未设置）")
	}
	return net.DialTimeout("unix", socket, 2*time.Second)
}
