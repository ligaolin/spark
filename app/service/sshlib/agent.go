package sshlib

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/ssh/agent"

	xssh "golang.org/x/crypto/ssh"
)

// parseUserCertificate 解析 OpenSSH 用户证书（*-cert-v01@openssh.com）。
func parseUserCertificate(certText string) (*xssh.Certificate, error) {
	pub, _, _, _, err := xssh.ParseAuthorizedKey([]byte(strings.TrimSpace(certText)))
	if err != nil {
		return nil, fmt.Errorf("解析 SSH 证书失败：%w", err)
	}
	cert, ok := pub.(*xssh.Certificate)
	if !ok {
		return nil, errors.New("提供的证书不是有效的 SSH 用户证书")
	}
	return cert, nil
}

// agentAuthMethod 使用本机 ssh-agent 中的密钥认证。提供 certificate 时，若 agent
// 中存在与证书公钥匹配的私钥，则用「证书 + 私钥」组合认证。返回的 closer 用于在
// 连接关闭时释放 agent 连接。
func agentAuthMethod(socket, certificate string) (xssh.AuthMethod, io.Closer, error) {
	conn, err := dialAgentSocket(strings.TrimSpace(socket))
	if err != nil {
		return nil, nil, fmt.Errorf("连接本地 SSH Agent 失败：%w", err)
	}
	ag := agent.NewClient(conn)
	signers, err := ag.Signers()
	if err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("读取 SSH Agent 密钥失败：%w", err)
	}
	if len(signers) == 0 {
		_ = conn.Close()
		return nil, nil, errors.New("本地 SSH Agent 中没有可用密钥")
	}
	if strings.TrimSpace(certificate) != "" {
		cert, cerr := parseUserCertificate(certificate)
		if cerr != nil {
			_ = conn.Close()
			return nil, nil, cerr
		}
		wrapped := make([]xssh.Signer, 0, len(signers))
		matched := false
		for _, s := range signers {
			if bytes.Equal(s.PublicKey().Marshal(), cert.Key.Marshal()) {
				certSigner, serr := xssh.NewCertSigner(cert, s)
				if serr != nil {
					_ = conn.Close()
					return nil, nil, fmt.Errorf("创建证书签名器失败：%w", serr)
				}
				wrapped = append(wrapped, certSigner)
				matched = true
			} else {
				wrapped = append(wrapped, s)
			}
		}
		if !matched {
			_ = conn.Close()
			return nil, nil, errors.New("SSH 证书与本地 SSH Agent 中的任何密钥都不匹配")
		}
		signers = wrapped
	}
	return xssh.PublicKeys(signers...), conn, nil
}
