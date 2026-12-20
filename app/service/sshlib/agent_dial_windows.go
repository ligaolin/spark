//go:build windows

package sshlib

import (
	"errors"
	"net"
	"os"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
)

const opensshAgentPipe = `\\.\pipe\openssh-ssh-agent`

// dialAgentSocket 连接本地 SSH Agent：优先使用显式 socket / $SSH_AUTH_SOCK，
// 否则使用 Windows OpenSSH 的命名管道。
func dialAgentSocket(socket string) (net.Conn, error) {
	if socket == "" {
		socket = strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK"))
	}
	if socket == "" {
		socket = opensshAgentPipe
	}
	if strings.HasPrefix(socket, `\\.\pipe\`) {
		timeout := 2 * time.Second
		conn, err := winio.DialPipe(socket, &timeout)
		if err != nil {
			return nil, errors.New("未找到本地 SSH Agent（请确认 OpenSSH 的 ssh-agent 服务已启动）")
		}
		return conn, nil
	}
	conn, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return nil, err
	}
	return conn, nil
}
