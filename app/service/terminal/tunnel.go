// SSH 端口转发 / 动态代理（SOCKS5）。
//
// 复用当前终端会话的 SSH 连接建立三类隧道，等价于：
//   - local  ：ssh -L <本机监听>：<远端目标>        （本地端口转发）
//   - remote ：ssh -R <远端监听>：<本机目标>        （远程端口转发）
//   - socks  ：ssh -D <本机监听>                    （动态 SOCKS5 代理）
//
// 隧道随会话关闭自动清理；监听默认绑定 127.0.0.1（纯端口时自动补前缀）。
// 转发核心（accept 循环、双向半关闭转发、SOCKS5 握手）复用 sshtunnel 包，
// 这里只负责校验参数并按会话记账。
package terminal

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"

	"spark/app/service/sshtunnel"
	"spark/app/service/types"
)

// sshTunnel 是一个活动隧道的会话侧记录：归属会话与列表序号。
type sshTunnel struct {
	id        string
	sessionID string
	seq       uint64 // 创建序号，仅用于列表稳定排序
	tunnel    *sshtunnel.Tunnel
}

func (tn *sshTunnel) info() types.Tunnel {
	status := "running"
	errMsg := tn.tunnel.LastError()
	if errMsg != "" {
		status = "error"
	} else if tn.tunnel.Closed() {
		status = "stopped"
	}
	return types.Tunnel{
		ID:       tn.id,
		Kind:     string(tn.tunnel.Kind()),
		BindAddr: tn.tunnel.Addr(),
		Target:   tn.tunnel.Target(),
		Status:   status,
		Error:    errMsg,
	}
}

// Tunnels returns all tunnels of a session, ordered by creation time.
func (t *TerminalService) Tunnels(sessionID string) []types.Tunnel {
	t.tunnelMu.Lock()
	list := make([]*sshTunnel, 0, len(t.tunnels))
	for _, tn := range t.tunnels {
		if tn.sessionID == sessionID {
			list = append(list, tn)
		}
	}
	t.tunnelMu.Unlock()

	// map 遍历顺序随机，必须显式按创建顺序排序，否则前端每 3 秒轮询都会跳动
	sort.Slice(list, func(i, j int) bool { return list[i].seq < list[j].seq })

	out := make([]types.Tunnel, 0, len(list))
	for _, tn := range list {
		out = append(out, tn.info())
	}
	return out
}

// OpenTunnel establishes a tunnel on the given session.
// kind ∈ {local, remote, socks}；bindAddr 为空或纯端口时默认 127.0.0.1（随机端口）。
// socksUser/socksPass 仅对 socks 生效：非空时为 SOCKS5 启用用户名/密码认证。
func (t *TerminalService) OpenTunnel(id, kind, bindAddr, target, socksUser, socksPass string) (types.Tunnel, error) {
	s := t.get(id)
	if s == nil {
		return types.Tunnel{}, fmt.Errorf("会话 %q 不存在", id)
	}

	var err error
	kind = strings.ToLower(strings.TrimSpace(kind))
	switch kind {
	case "local", "remote":
		needLabel, targetLabel, verb := "远程目标", "远程目标", "本地"
		if kind == "remote" {
			needLabel, targetLabel, verb = "本机目标", "本机目标", "远程"
		}
		if strings.TrimSpace(target) == "" {
			return types.Tunnel{}, fmt.Errorf("%s转发需要填写「%s」地址（host:port）", verb, needLabel)
		}
		target, err = sshtunnel.NormalizeTarget(target)
		if err != nil {
			return types.Tunnel{}, fmt.Errorf("%s无效：%w", targetLabel, err)
		}
	case "socks":
		target = ""
		socksUser = strings.TrimSpace(socksUser)
	default:
		return types.Tunnel{}, errors.New("不支持的转发类型（仅支持 local / remote / socks）")
	}

	addr, err := sshtunnel.NormalizeBindAddr(bindAddr)
	if err != nil {
		return types.Tunnel{}, err
	}
	tun, err := sshtunnel.New(s.client.Client, sshtunnel.Kind(kind), addr, target, socksUser, socksPass)
	if err != nil {
		return types.Tunnel{}, fmt.Errorf("创建监听失败: %w", err)
	}

	t.ensure()
	seq := atomic.AddUint64(&t.tunnelSeq, 1)
	tn := &sshTunnel{
		id:        types.NewID(),
		sessionID: id,
		seq:       seq,
		tunnel:    tun,
	}
	t.tunnelMu.Lock()
	t.tunnels[tn.id] = tn
	t.tunnelMu.Unlock()
	return tn.info(), nil
}

// CloseTunnel closes and releases a tunnel by id.
func (t *TerminalService) CloseTunnel(tunnelID string) error {
	t.tunnelMu.Lock()
	tn := t.tunnels[tunnelID]
	delete(t.tunnels, tunnelID)
	t.tunnelMu.Unlock()
	if tn == nil {
		return nil
	}
	tn.tunnel.Close()
	return nil
}

// closeTunnelsFor closes every tunnel belonging to a session (called when the
// session is removed).
func (t *TerminalService) closeTunnelsFor(sessionID string) {
	t.tunnelMu.Lock()
	var toClose []*sshTunnel
	for id, tn := range t.tunnels {
		if tn.sessionID == sessionID {
			toClose = append(toClose, tn)
			delete(t.tunnels, id)
		}
	}
	t.tunnelMu.Unlock()
	for _, tn := range toClose {
		tn.tunnel.Close()
	}
}
