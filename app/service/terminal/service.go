// Package terminal implements interactive SSH terminal sessions
// exposed to the frontend as a Wails service.
package terminal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"spark/app/service/logx"
	"spark/app/service/settings"
	"spark/app/service/sshconn"
	"spark/app/service/sshlib"
	"spark/app/service/types"

	"github.com/wailsapp/wails/v3/pkg/application"
	xssh "golang.org/x/crypto/ssh"
)

// TerminalService manages interactive SSH terminal sessions.
// Each session streams its output to the frontend through the
// "terminal:output" event and announces termination with "terminal:exit".
type TerminalService struct {
	mu       sync.RWMutex
	sessions map[string]*sshSession

	// lastCwd 按 serverKey 记住上次工作目录（来自 OSC 7 或初始目录），
	// 断线重连时把新会话 cd 回该目录。
	cwdMu   sync.Mutex
	lastCwd map[string]string

	tunnelMu  sync.Mutex
	tunnels   map[string]*sshTunnel
	tunnelSeq uint64 // 隧道创建序号（列表排序用）
}

type sshSession struct {
	id string
	// serverKey 是 user@host:port，用于把 AI 对话历史按服务器归类，
	// 重连后（session id 变化）仍能找回同一台服务器的记录。
	serverKey string
	client    *sshlib.Client
	sess      *xssh.Session
	stdin     io.WriteCloser

	stopKA chan struct{}
	kaOnce sync.Once
	kaWg   sync.WaitGroup

	mu     sync.Mutex
	closed bool
	// writeMu 仅串行化 stdin 写入，独立于 mu：阻塞的网络写不应拖住输出读取
	// （appendTail）和 IsConnected 等状态查询。
	writeMu sync.Mutex
	// tail 是最近一段 PTY 原始输出（含 ANSI 控制序列），供 AI 助手读取
	// "终端刚才发生了什么"（见 RecentOutput），避免它对着报错一问三不知。
	// 用定长环形缓冲，避免每来一块输出就整体搬移一次（旧实现是 O(n²)）。
	tailRing []byte
	tailPos  int
	tailLen  int

	// 输出合批：把细碎的 PTY 数据块按 ~16ms 窗口合并成一次事件发给前端，
	// 大幅降低跨进程事件与 xterm 写入次数（大文件 cat / 日志刷屏时尤其明显）。
	// logW 与 flushOutputLocked 都受 outMu 保护。
	outMu     sync.Mutex
	outBuf    []byte
	outTimer  *time.Timer
	outClosed bool
	logW      *asyncLogWriter

	// manual 表示用户主动断开（标签关闭 / 点断开），watch 据此不把退出判为异常。
	manual bool
	// lastCwd 最近一次从 OSC 7 或初始目录得到的工作目录；cwdBuf 是跨数据块
	// 拼接 OSC 序列的滚动缓冲（均受 mu 保护）。
	lastCwd string
	cwdBuf  []byte
}

// ServiceName implements application.ServiceName.
func (t *TerminalService) ServiceName() string { return "TerminalService" }

// Shared instance so the terminal AI agent can run commands on existing
// sessions without a frontend round-trip.
var global *TerminalService

// sessionClosedHook 在会话彻底关闭后回调（供上层释放按 sessionId 缓存的资源，
// 如 AI 对话内存缓存），由 main 装配，避免 terminal ↔ agent 循环依赖。
var sessionClosedHook func(sessionID string)

// SetSessionClosedHook registers a callback invoked when a terminal session closes.
func SetSessionClosedHook(fn func(sessionID string)) { sessionClosedHook = fn }

// SetGlobal registers the shared TerminalService instance (called from main).
func SetGlobal(t *TerminalService) { global = t }

// IsSessionConnected reports whether a session id is alive (agent pre-check).
func IsSessionConnected(id string) bool {
	if global == nil {
		return false
	}
	return global.IsConnected(id)
}

// serverKeyFor builds the stable per-server key used to group AI history.
func serverKeyFor(opts types.ConnectOptions) string {
	user := strings.TrimSpace(opts.Username)
	host := strings.ToLower(strings.TrimSpace(opts.Host))
	port := opts.Port
	if port <= 0 || port > 65535 {
		port = 22
	}
	return fmt.Sprintf("%s@%s:%d", user, host, port)
}

// SessionServerKey returns the "user@host:port" key of a live session.
func SessionServerKey(id string) string {
	if global == nil {
		return ""
	}
	s := global.get(id)
	if s == nil {
		return ""
	}
	return s.serverKey
}

// ServerKey exposes the session's server key as a frontend binding.
func (t *TerminalService) ServerKey(id string) string {
	s := t.get(id)
	if s == nil {
		return ""
	}
	return s.serverKey
}

// ExecCommand runs a command on an existing session through a fresh SSH exec
// channel, returning combined output and exit code.
func ExecCommand(id, command string) (string, int, error) {
	return ExecCommandContext(context.Background(), id, command)
}

// ExecCommandContext 与 ExecCommand 相同，但 ctx 被取消时立即向远端命令发送
// SIGKILL 并关闭 exec 通道（供可取消的 AI 助手命令执行使用）。
func ExecCommandContext(ctx context.Context, id, command string) (string, int, error) {
	if global == nil {
		return "", -1, errors.New("终端服务未初始化")
	}
	return global.runCommandWithContext(ctx, id, command, 180*time.Second)
}

// Connect establishes an SSH connection and starts an interactive shell.
// It returns the new session id.
func (t *TerminalService) Connect(opts types.ConnectOptions) (string, error) {
	if strings.TrimSpace(opts.Host) == "" {
		return "", errors.New("主机地址不能为空")
	}
	if opts.Port <= 0 || opts.Port > 65535 {
		opts.Port = 22
	}
	opts = sshconn.Resolve(opts)
	serverKey := serverKeyFor(opts)
	// 断线重连：恢复该服务器上次的工作目录（OSC 7 上报或上次初始目录）
	if opts.RestoreCwd && strings.TrimSpace(opts.DefaultDir) == "" {
		if cwd := t.lastCwdFor(serverKey); cwd != "" {
			opts.DefaultDir = cwd
		}
	}

	client, err := sshlib.Dial(opts)
	if err != nil {
		if werr := sshlib.AsHostKeyError(err); werr != nil {
			return "", werr
		}
		return "", fmt.Errorf("SSH 连接失败: %w", err)
	}

	sess, err := client.NewSession()
	if err != nil {
		client.Close()
		return "", fmt.Errorf("创建 SSH 会话失败: %w", err)
	}

	id := opts.SessionID
	if id == "" {
		id = types.NewID()
	}

	// SSH Agent 转发：转发失败（本地 agent 不可用 / 注册处理器失败）时快速失败，
	// 避免用户以为已开启转发但实际没生效。
	if opts.ForwardAgent {
		if err := setupAgentForwarding(client.Client, sess); err != nil {
			sess.Close()
			client.Close()
			return "", err
		}
	}

	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		client.Close()
		return "", fmt.Errorf("获取标准输入失败: %w", err)
	}

	s := &sshSession{
		id:        id,
		serverKey: serverKey,
		client:    client,
		sess:      sess,
		stdin:     stdin,
		stopKA:    make(chan struct{}),
		lastCwd:   strings.TrimSpace(opts.DefaultDir),
	}
	if s.lastCwd != "" {
		t.rememberCwd(serverKey, s.lastCwd)
	}
	if lw := openTerminalLog(opts, id); lw != nil {
		s.logW = newAsyncLogWriter(lw)
	}

	// 保活：定期发送 SSH keepalive，连接死亡（网络中断/空闲超时被断开）时
	// 关闭客户端，触发下方 watch 的 terminal:exit 通知前端（间隔可在设置中调整）
	if ka := settings.GetInt("keepalive.interval", 20); ka > 0 {
		s.kaWg.Add(1)
		go func() {
			defer s.kaWg.Done()
			sshlib.KeepAliveLoop(s.stopKA, func() error {
				_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
				return err
			}, time.Duration(ka)*time.Second, 10*time.Second, 3, func() {
				// close() 会等待 kaWg（含当前保活协程）退出，这里必须异步调用，
				// 否则保活协程等待自己退出，永久死锁（表现为标签显示已连接但输入全被拒）。
				go s.close()
			})
		}()
	}

	// Merge stdout and stderr into one stream forwarded to the frontend.
	out := &outputWriter{svc: t, id: id, sess: s}
	sess.Stdout = out
	sess.Stderr = out

	rows, cols := opts.Rows, opts.Cols
	if rows <= 0 {
		rows = 24
	}
	if cols <= 0 {
		cols = 80
	}
	modes := xssh.TerminalModes{
		xssh.ECHO:          1,
		xssh.TTY_OP_ISPEED: 14400,
		xssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		s.close()
		return "", fmt.Errorf("申请 PTY 失败: %w", err)
	}

	if opts.Shell != "" {
		err = sess.Start(opts.Shell)
	} else {
		err = sess.Shell()
	}
	if err != nil {
		s.close()
		return "", fmt.Errorf("启动远程 shell 失败: %w", err)
	}
	// 初始目录：启动 shell 后立即 cd 过去（兼容 bash/zsh/fish/sh 与
	// Windows OpenSSH 的 PowerShell；比包装 exec 命令更稳妥）
	if dir := strings.TrimSpace(opts.DefaultDir); dir != "" {
		s.writeMu.Lock()
		_, werr := stdin.Write([]byte("cd " + shQuote(dir) + "\r"))
		s.writeMu.Unlock()
		if werr != nil {
			s.close()
			return "", fmt.Errorf("设置初始目录失败: %w", werr)
		}
	}
	// 启动后自动执行的命令（例如 docker exec 进入容器）；只取单行，避免注入多余控制字符
	if initCmd := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(opts.InitCommand)); initCmd != "" {
		s.writeMu.Lock()
		_, werr := stdin.Write([]byte(initCmd + "\r"))
		s.writeMu.Unlock()
		if werr != nil {
			s.close()
			return "", fmt.Errorf("执行初始命令失败: %w", werr)
		}
	}

	t.ensure()
	t.mu.Lock()
	t.sessions[id] = s
	t.mu.Unlock()

	go t.watch(s)
	return id, nil
}

// Write forwards terminal input (keystrokes) to the remote session.
func (t *TerminalService) Write(id, data string) error {
	s := t.get(id)
	if s == nil {
		return fmt.Errorf("会话 %q 不存在", id)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("会话已关闭")
	}
	stdin := s.stdin
	s.mu.Unlock()

	// 持 writeMu 而不是 mu：保证按键顺序的同时，慢速网络写不会阻塞输出线程。
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := stdin.Write([]byte(data))
	return err
}

// Resize adjusts the remote PTY size (rows x cols).
func (t *TerminalService) Resize(id string, rows, cols int) error {
	s := t.get(id)
	if s == nil {
		return fmt.Errorf("会话 %q 不存在", id)
	}
	if rows <= 0 || cols <= 0 {
		return errors.New("行数和列数必须为正数")
	}
	return s.sess.WindowChange(rows, cols)
}

// Disconnect closes the session and its underlying SSH connection.
func (t *TerminalService) Disconnect(id string) error {
	if s := t.get(id); s != nil {
		s.mu.Lock()
		s.manual = true
		s.mu.Unlock()
	}
	t.removeSession(id)
	return nil
}

// IsConnected reports whether the session is still alive.
func (t *TerminalService) IsConnected(id string) bool {
	s := t.get(id)
	return s != nil && !s.isClosed()
}

// RunCommand executes a command on the session's SSH connection (separate
// channel, independent of the interactive PTY) and returns its combined
// output. Commands that exit non-zero still return their output.
func (t *TerminalService) RunCommand(id, command string) (string, error) {
	out, _, err := t.runCommandWithExit(id, command)
	return out, err
}

// runCommandWithExit runs a command and also reports its exit code.
// A non-zero exit code still returns the output without an error.
func (t *TerminalService) runCommandWithExit(id, command string) (string, int, error) {
	return t.runCommandWithTimeout(id, command, 120*time.Second)
}

// runCommandWithTimeout runs a command with a custom timeout.
func (t *TerminalService) runCommandWithTimeout(id, command string, timeout time.Duration) (string, int, error) {
	return t.runCommandWithContext(context.Background(), id, command, timeout)
}

// killCommandSession 向远端命令发送 SIGKILL 并等待读取协程结束；远端进程若
// 处于 D 状态 / 不响应 SIGKILL，有界等待后强制关闭通道，避免调用方永久挂起。
func killCommandSession(sess *xssh.Session, wg *sync.WaitGroup) {
	_ = sess.Signal(xssh.SIGKILL)
	finished := make(chan struct{})
	go func() {
		wg.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		_ = sess.Close()
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
		}
	}
}

// runCommandWithContext runs a command with a custom timeout and cancellation.
func (t *TerminalService) runCommandWithContext(ctx context.Context, id, command string, timeout time.Duration) (string, int, error) {
	s := t.get(id)
	if s == nil {
		return "", -1, fmt.Errorf("会话 %q 不存在", id)
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return "", -1, errors.New("会话已关闭")
	}

	sess, err := s.client.NewSession()
	if err != nil {
		return "", -1, fmt.Errorf("创建命令会话失败: %w", err)
	}
	defer sess.Close()

	stdout, err := sess.StdoutPipe()
	if err != nil {
		return "", -1, fmt.Errorf("获取标准输出失败: %w", err)
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		return "", -1, fmt.Errorf("获取标准错误失败: %w", err)
	}

	// 用 StdoutPipe/StderrPipe 显式读取，并用 WaitGroup 等读取协程写完。
	// 否则 x/crypto/ssh 的 Wait() 可能在输出协程写完前就返回，导致
	// 命令输出为空或截断（df -h 这类短输出尤其容易踩到）。
	var out, errBuf syncBuffer
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(&out, stdout) }()
	go func() { defer wg.Done(); _, _ = io.Copy(&errBuf, stderr) }()

	if err := sess.Start(command); err != nil {
		return "", -1, fmt.Errorf("启动命令失败: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()

	// 用 NewTimer + Stop：命令正常返回后不留下一个要等满超时才释放的定时器
	// （进程列表 / IP 状态是定时轮询的，每个请求都会走这里）。
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		wg.Wait()
		if err != nil {
			var exitErr *xssh.ExitError
			if errors.As(err, &exitErr) {
				return out.String(), exitErr.ExitStatus(), nil
			}
			return "", -1, fmt.Errorf("执行命令失败: %w", err)
		}
		return out.String(), 0, nil
	case <-ctx.Done():
		killCommandSession(sess, &wg)
		return out.String(), -1, fmt.Errorf("命令已取消: %w", ctx.Err())
	case <-timer.C:
		killCommandSession(sess, &wg)
		return out.String(), -1, fmt.Errorf("命令执行超时（%d 秒），已终止", int(timeout.Seconds()))
	}
}

// syncBuffer 是并发安全的限长输出缓冲：超时分支可能在读取协程尚未退出时
// 读取已收集的输出，用锁避免数据竞争。最多保留 maxSyncBufferSize 字节，
// 超出部分丢弃并标记截断，防止 cat 大文件等命令把应用内存撑爆。
type syncBuffer struct {
	mu        sync.Mutex
	b         bytes.Buffer
	truncated bool
}

// maxSyncBufferSize 单个命令输出保留上限（4MB）。
const maxSyncBufferSize = 4 << 20

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 始终返回 len(p)，让 io.Copy 继续把管道读空，避免远端命令因写阻塞而卡住。
	remain := maxSyncBufferSize - s.b.Len()
	if remain <= 0 {
		s.truncated = true
		return len(p), nil
	}
	if len(p) > remain {
		s.b.Write(p[:remain])
		s.truncated = true
		return len(p), nil
	}
	_, _ = s.b.Write(p)
	return len(p), nil
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.b.String()
	if s.truncated {
		out += "\n…（输出超过 4MB，已截断）"
	}
	return out
}

// processListScript 列出远程进程（前 200 个，前端按 CPU 排序）
const processListScript = "ps -eo pid,ppid,user,%cpu,%mem,rss,stat,args 2>/dev/null | head -200"

const processListScriptFallback = "ps aux 2>/dev/null | head -200"

// ProcessList returns the remote process table (Linux ps).
func (t *TerminalService) ProcessList(id string) ([]types.ProcessInfo, error) {
	out, err := t.RunCommand(id, processListScript)
	if err != nil {
		return nil, err
	}
	list := parsePsEO(out)
	if len(list) == 0 {
		// 兼容 busybox 等不支持 -eo 的环境
		if out2, err2 := t.RunCommand(id, processListScriptFallback); err2 == nil {
			list = parsePsAux(out2)
		}
	}
	return list, nil
}

// KillProcess force-kills a remote process by PID.
func (t *TerminalService) KillProcess(id string, pid int) error {
	if pid <= 0 {
		return errors.New("无效的进程号")
	}
	out, code, err := t.runCommandWithExit(id, fmt.Sprintf("kill -9 %d", pid))
	if err != nil {
		return err
	}
	if code != 0 {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = fmt.Sprintf("kill 返回退出码 %d（可能权限不足）", code)
		}
		return errors.New(msg)
	}
	return nil
}

// processSignals 允许通过 SignalProcess 发送的信号白名单（避免任意字符串拼进命令）。
var processSignals = map[string]bool{
	"TERM": true, "KILL": true, "HUP": true, "INT": true, "QUIT": true,
	"USR1": true, "USR2": true, "STOP": true, "CONT": true,
}

// SignalProcess sends a POSIX signal (TERM/KILL/HUP/INT/QUIT/USR1/USR2/STOP/CONT)
// to a remote process by PID.
func (t *TerminalService) SignalProcess(id string, pid int, signal string) error {
	if pid <= 0 {
		return errors.New("无效的进程号")
	}
	sig := strings.ToUpper(strings.TrimSpace(signal))
	if !processSignals[sig] {
		return errors.New("不支持的信号类型")
	}
	out, code, err := t.runCommandWithExit(id, fmt.Sprintf("kill -%s %d", sig, pid))
	if err != nil {
		return err
	}
	if code != 0 {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = fmt.Sprintf("kill -%s 返回退出码 %d（可能权限不足或进程不存在）", sig, code)
		}
		return errors.New(msg)
	}
	return nil
}

func parsePsEO(out string) []types.ProcessInfo {
	var list []types.ProcessInfo
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "PID") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 7 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue
		}
		cpu, _ := strconv.ParseFloat(fields[3], 64)
		mem, _ := strconv.ParseFloat(fields[4], 64)
		rss, _ := strconv.ParseInt(fields[5], 10, 64)
		list = append(list, types.ProcessInfo{
			PID:     pid,
			PPID:    ppid,
			User:    fields[2],
			CPU:     cpu,
			Mem:     mem,
			RSS:     rss,
			Stat:    fields[6],
			Command: strings.Join(fields[7:], " "),
		})
	}
	return list
}

func parsePsAux(out string) []types.ProcessInfo {
	var list []types.ProcessInfo
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "USER") {
			continue
		}
		fields := strings.Fields(line)
		// ps aux 格式: USER PID %CPU %MEM VSZ RSS TTY STAT START TIME COMMAND
		// 至少需要 11 个字段（COMMAND 可能包含空格）
		if len(fields) < 11 {
			continue
		}
		pid, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		cpu, _ := strconv.ParseFloat(fields[2], 64)
		mem, _ := strconv.ParseFloat(fields[3], 64)
		rss, _ := strconv.ParseInt(fields[5], 10, 64)
		list = append(list, types.ProcessInfo{
			PID:     pid,
			User:    fields[0],
			CPU:     cpu,
			Mem:     mem,
			RSS:     rss,
			Stat:    fields[7],
			Command: strings.Join(fields[10:], " "),
		})
	}
	return list
}

// serverInfoScript 采集服务器基础信息。刻意只使用 cat / uname / nproc / df
// 这类最基础的命令，把 /proc 原始内容原样输出，解析全部在 Go 侧完成，
// 避免依赖 grep/awk/cut 等文本工具（最小化容器里可能缺失导致整段失败）。
//
// 关键稳定性措施：
// 1. df 使用 -l 只显示本地文件系统，避免 NFS/CIFS 等网络挂载卡死
// 2. df 失败时回退到无 -l 的版本（兼容 busybox）
// 3. 每个可能阻塞的 I/O 命令都用纯 shell 方式设置 5 秒超时
const serverInfoScript = `
echo "@@HOSTNAME@@"
cat /proc/sys/kernel/hostname 2>/dev/null
echo "@@OSRELEASE@@"
cat /etc/os-release 2>/dev/null
echo "@@KERNEL@@"
uname -r 2>/dev/null
echo "@@ARCH@@"
uname -m 2>/dev/null
echo "@@UPTIME@@"
cat /proc/uptime 2>/dev/null
echo "@@CPUINFO@@"
cat /proc/cpuinfo 2>/dev/null
echo "@@NPROC@@"
nproc 2>/dev/null
echo "@@LOAD@@"
cat /proc/loadavg 2>/dev/null
echo "@@MEMINFO@@"
cat /proc/meminfo 2>/dev/null
echo "@@DISKS@@"
# 优先本地文件系统（防 NFS 卡死）；busybox 不支持 -l 时回退
(df -kP -l 2>/dev/null || df -kP 2>/dev/null)
`

// shQuote 用单引号包裹 shell 参数（内部单引号做标准转义），
// 保证脚本无论服务器登录 shell 是 sh/bash/csh/fish 都能以 POSIX sh 语义执行。
func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ServerInfo queries basic server information (OS, CPU, memory, disks).
// 内置重试机制：首次失败后会短暂等待重试一次，提高不稳定网络下的成功率。
func (t *TerminalService) ServerInfo(id string) (*types.ServerInfo, error) {
	info, err := t.serverInfoOnce(id)
	if err != nil || isServerInfoEmpty(info) {
		// 首次失败或拿到空数据，短暂等待后重试一次
		select {
		case <-time.After(200 * time.Millisecond):
		}
		info2, err2 := t.serverInfoOnce(id)
		if err2 == nil && !isServerInfoEmpty(info2) {
			return info2, nil
		}
		// 重试也失败，如果首次有部分数据就返回首次的
		if info != nil && !isServerInfoEmpty(info) {
			return info, nil
		}
		if err2 != nil {
			return info2, err2
		}
	}
	return info, err
}

// serverInfoOnce 执行一次服务器信息采集（内部方法）。
func (t *TerminalService) serverInfoOnce(id string) (*types.ServerInfo, error) {
	out, _, err := t.runCommandWithTimeout(id, "sh -c "+shQuote(serverInfoScript), 20*time.Second)
	// 即使脚本超时或部分失败，也尝试解析已获取到的输出
	info := parseServerInfo(out)
	if err != nil && isServerInfoEmpty(info) {
		return nil, err
	}

	// 整段脚本异常时，逐条兜底获取最基本信息
	if info.Hostname == "" {
		info.Hostname = firstNonEmpty(t.runCommandQuiet(id, "hostname 2>/dev/null"))
	}
	if info.OS == "" {
		info.OS = firstNonEmpty(t.runCommandQuiet(id, "uname -s 2>/dev/null"))
	}
	if info.Kernel == "" {
		info.Kernel = firstNonEmpty(t.runCommandQuiet(id, "uname -r 2>/dev/null"))
	}
	return info, nil
}

// isServerInfoEmpty 判断服务器信息是否完全为空（所有关键字段都缺失）。
func isServerInfoEmpty(info *types.ServerInfo) bool {
	if info == nil {
		return true
	}
	return info.Hostname == "" && info.CPUCores == 0 && info.MemoryTotal == 0 && len(info.Disks) == 0
}

// runCommandQuiet 执行命令并忽略错误（只用于信息兜底）。
func (t *TerminalService) runCommandQuiet(id, command string) string {
	out, _, err := t.runCommandWithTimeout(id, command, 10*time.Second)
	if err != nil {
		return ""
	}
	return out
}

func firstNonEmpty(out string) string {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

func parseServerInfo(out string) *types.ServerInfo {
	info := &types.ServerInfo{}
	section := ""
	var cpuinfo, meminfo, diskLines []string
	nprocVal := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "@@") && strings.HasSuffix(line, "@@") {
			section = strings.Trim(line, "@")
			switch section {
			case "CPUINFO":
				cpuinfo = cpuinfo[:0]
			case "MEMINFO":
				meminfo = meminfo[:0]
			case "DISKS":
				diskLines = diskLines[:0]
			}
			continue
		}
		if line == "" {
			continue
		}
		switch section {
		case "HOSTNAME":
			if info.Hostname == "" {
				info.Hostname = line
			}
		case "OSRELEASE":
			if i := strings.Index(line, "PRETTY_NAME="); i >= 0 && info.OS == "" {
				info.OS = strings.Trim(strings.TrimPrefix(line[i+len("PRETTY_NAME="):], `"`), `"`)
			}
		case "KERNEL":
			if info.Kernel == "" {
				info.Kernel = line
			}
		case "ARCH":
			if info.Arch == "" {
				info.Arch = line
			}
		case "UPTIME":
			if info.Uptime == "" {
				fields := strings.Fields(line)
				if len(fields) >= 1 {
					// /proc/uptime 是 "秒 空闲秒" 的浮点数格式
					if sec, err := strconv.ParseFloat(fields[0], 64); err == nil {
						info.Uptime = humanUptime(int64(sec))
					}
				}
			}
		case "CPUINFO":
			cpuinfo = append(cpuinfo, line)
		case "NPROC":
			if nprocVal == "" {
				nprocVal = line
			}
		case "LOAD":
			if info.Load1 == 0 && info.Load5 == 0 && info.Load15 == 0 {
				fields := strings.Fields(line)
				if len(fields) >= 3 {
					info.Load1, _ = strconv.ParseFloat(fields[0], 64)
					info.Load5, _ = strconv.ParseFloat(fields[1], 64)
					info.Load15, _ = strconv.ParseFloat(fields[2], 64)
				}
			}
		case "MEMINFO":
			meminfo = append(meminfo, line)
		case "DISKS":
			if !strings.HasPrefix(line, "Filesystem") {
				diskLines = append(diskLines, line)
			}
		}
	}

	// CPU：/proc/cpuinfo 原始内容在 Go 里解析（兼容 Intel "model name" 与 ARM "Processor"/"Hardware"）
	info.CPUModel, info.CPUCores = parseCPUInfo(cpuinfo)
	if info.CPUCores == 0 {
		info.CPUCores, _ = strconv.Atoi(nprocVal)
	}

	// 内存：/proc/meminfo 在 Go 里解析（MemAvailable 缺失时退回 MemFree）
	info.MemoryTotal, info.MemoryAvail = parseMemInfo(meminfo)
	info.MemoryUsed = info.MemoryTotal - info.MemoryAvail
	if info.MemoryUsed < 0 {
		info.MemoryUsed = 0
	}

	// 磁盘：df -kP 输出
	for _, l := range diskLines {
		fields := strings.Fields(l)
		if len(fields) < 5 {
			continue
		}
		fs, size, used, avail := fields[0], fields[1], fields[2], fields[3]
		if isPseudoFs(fs) {
			continue
		}
		pct, _ := strconv.Atoi(strings.TrimSuffix(fields[4], "%"))
		// 挂载点可能含空格，取第 5 列之后的内容
		mount := strings.Join(fields[5:], " ")
		info.Disks = append(info.Disks, types.DiskInfo{
			Mount:      mount,
			Size:       kbToBytes(size),
			Used:       kbToBytes(used),
			Avail:      kbToBytes(avail),
			UsePercent: pct,
		})
	}
	// 只有完全没拿到任何信息时才提示"非 Linux"；部分信息缺失时静默展示已有的
	if info.Hostname == "" && info.CPUCores == 0 && info.MemoryTotal == 0 && len(info.Disks) == 0 {
		info.Error = "未能获取系统信息（可能不是 Linux 服务器）"
	}
	return info
}

// parseCPUInfo 从 /proc/cpuinfo 原始内容解析 CPU 型号与核心数。
func parseCPUInfo(lines []string) (model string, cores int) {
	for _, line := range lines {
		if strings.HasPrefix(line, "processor") {
			cores++
		}
		if model != "" {
			continue
		}
		if i := strings.Index(line, ":"); i >= 0 {
			key := strings.TrimSpace(line[:i])
			switch key {
			case "model name", "Processor", "Hardware":
				model = strings.TrimSpace(line[i+1:])
			}
		}
	}
	return model, cores
}

// parseMemInfo 从 /proc/meminfo 原始内容解析内存总量与可用量（bytes）。
func parseMemInfo(lines []string) (total, avail int64) {
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		val, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch key {
		case "MemTotal":
			total = val * 1024
		case "MemAvailable":
			avail = val * 1024
		case "MemFree":
			if avail == 0 {
				avail = val * 1024
			}
		}
	}
	return total, avail
}

func isPseudoFs(fs string) bool {
	switch fs {
	case "tmpfs", "overlay", "devtmpfs", "udev", "none", "proc", "sysfs", "cgroup", "cgroup2", "mqueue", "devpts", "securityfs", "debugfs", "pstore", "bpf", "hugetlbfs", "tracefs", "configfs", "fusectl", "binfmt_misc", "autofs", "efivarfs":
		return true
	}
	return strings.HasPrefix(fs, "shm")
}

func kbToBytes(v string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil {
		return 0
	}
	return n * 1024
}

func humanUptime(sec int64) string {
	if sec <= 0 {
		return ""
	}
	days := sec / 86400
	hours := (sec % 86400) / 3600
	mins := (sec % 3600) / 60
	if days > 0 {
		return fmt.Sprintf("%d 天 %d 小时 %d 分", days, hours, mins)
	}
	if hours > 0 {
		return fmt.Sprintf("%d 小时 %d 分", hours, mins)
	}
	return fmt.Sprintf("%d 分", mins)
}

// networkInfoScript 采集服务器网络基础信息。刻意只保留最快、最不会挂起的
// 文件读取与 ip/ifconfig 命令（原始内容在 Go 侧解析）；较慢的监听端口
// （ss/netstat）已拆到 networkListenersScript 单独采集，互不拖累。
const networkInfoScript = `
echo "@@DEV@@"
cat /proc/net/dev 2>/dev/null
echo "@@DNS@@"
cat /etc/resolv.conf 2>/dev/null
echo "@@LINK@@"
(ip -o link show 2>/dev/null || ifconfig -a 2>/dev/null)
echo "@@ADDR@@"
(ip -o addr show 2>/dev/null || ifconfig -a 2>/dev/null)
echo "@@ROUTE@@"
(ip route 2>/dev/null || route -n 2>/dev/null || netstat -rn 2>/dev/null)
`

// networkListenersScript 只采集监听端口，带完整回退链；单独执行，超时/失败
// 不影响基础网络信息。
const networkListenersScript = `(ss -tulnp 2>/dev/null || ss -tuln 2>/dev/null || netstat -tulnp 2>/dev/null || netstat -tuln 2>/dev/null)`

// ipListScript 采集服务器网卡上的全部 IPv4（ip / ifconfig / hostname -I 三级
// 回退），原始输出在 Go 侧解析。不用 curl 探测公网 IP，避免外网不可达时拖慢。
const ipListScript = `(ip -o addr show 2>/dev/null || ifconfig 2>/dev/null || hostname -I 2>/dev/null)`

// NetworkInfo gathers interfaces, routes and DNS. 内置重试：首次失败或拿到空数据
// 时短暂等待后重试一次，降低不稳定网络下偶尔采集失败导致的界面闪烁。
func (t *TerminalService) NetworkInfo(id string) (*types.NetworkInfo, error) {
	info, err := t.networkInfoOnce(id)
	if err != nil || isNetworkInfoEmpty(info) {
		select {
		case <-time.After(150 * time.Millisecond):
		}
		info2, err2 := t.networkInfoOnce(id)
		if err2 == nil && !isNetworkInfoEmpty(info2) {
			return info2, nil
		}
		if info != nil && !isNetworkInfoEmpty(info) {
			return info, nil
		}
		if err2 != nil {
			return info2, err2
		}
	}
	return info, err
}

func (t *TerminalService) networkInfoOnce(id string) (*types.NetworkInfo, error) {
	out, _, err := t.runCommandWithTimeout(id, "sh -c "+shQuote(networkInfoScript), 15*time.Second)
	info := parseNetworkInfo(out)
	if err != nil && isNetworkInfoEmpty(info) {
		return nil, err
	}
	return info, nil
}

func isNetworkInfoEmpty(info *types.NetworkInfo) bool {
	if info == nil {
		return true
	}
	return len(info.Interfaces) == 0 && len(info.Routes) == 0 && len(info.DNS) == 0
}

// IpStatus gathers the remote host's IPv4 addresses (all, not just private),
// for the terminal status bar.
func (t *TerminalService) IpStatus(id string) (*types.IpStatus, error) {
	out, _, err := t.runCommandWithTimeout(id, "sh -c "+shQuote(ipListScript), 10*time.Second)
	ips := extractIPv4s(out)
	if err != nil && len(ips) == 0 {
		return nil, err
	}
	return &types.IpStatus{IPs: ips}, nil
}

// extractIPv4s pulls IPv4 addresses out of `ip -o addr show` / `ifconfig` /
// `hostname -I` output. 只取关键字 inet / addr: 后面的地址（排除 netmask /
// broadcast），hostname -I 这类纯 IP 行则整行解析；去重并过滤回环、链路本地。
func extractIPv4s(out string) []string {
	seen := map[string]bool{}
	var ips []string
	add := func(raw string) {
		ip := raw
		if i := strings.IndexByte(ip, '/'); i >= 0 {
			ip = ip[:i]
		}
		ip = strings.TrimPrefix(ip, "addr:")
		parsed := net.ParseIP(ip)
		if parsed == nil || parsed.To4() == nil {
			return
		}
		v4 := parsed.To4()
		if v4[0] == 127 || (v4[0] == 169 && v4[1] == 254) {
			return
		}
		if seen[ip] {
			return
		}
		seen[ip] = true
		ips = append(ips, ip)
	}

	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		hasInet := false
		for i := 0; i < len(fields); i++ {
			if fields[i] == "inet" {
				hasInet = true
				if i+1 < len(fields) {
					add(fields[i+1])
				}
			}
		}
		// hostname -I 输出是纯空格分隔的 IP（无 inet 关键字）
		if !hasInet {
			for _, f := range fields {
				add(f)
			}
		}
	}
	return ips
}

// NetworkListeners returns the remote listening sockets (ss / netstat).
func (t *TerminalService) NetworkListeners(id string) ([]types.NetListener, error) {
	out, _, err := t.runCommandWithTimeout(id, networkListenersScript, 15*time.Second)
	list := parseListeners(out)
	if err != nil && len(list) == 0 {
		return nil, err
	}
	return list, nil
}

// splitSections splits marker-delimited script output into section → content.
func splitSections(out string) map[string]string {
	m := map[string]string{}
	section := ""
	var b strings.Builder
	flush := func() {
		if section != "" {
			m[section] = b.String()
			b.Reset()
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "@@") && strings.HasSuffix(line, "@@") {
			flush()
			section = strings.Trim(line, "@")
			continue
		}
		if section != "" {
			b.WriteString(line)
			b.WriteString("\n")
		}
	}
	flush()
	return m
}

func parseNetworkInfo(out string) *types.NetworkInfo {
	info := &types.NetworkInfo{}
	sections := splitSections(out)

	ifaces := parseNetDev(sections["DEV"])
	linkLines := nonEmptyLines(sections["LINK"])
	addrLines := nonEmptyLines(sections["ADDR"])

	if isIPLinkFormat(linkLines) {
		for _, l := range linkLines {
			applyIPLinkLine(ifaces, l)
		}
		for _, l := range addrLines {
			applyIPAddrLine(ifaces, l)
		}
	} else {
		applyIfconfigLines(ifaces, linkLines)
	}

	for _, name := range sortedIfaceNames(ifaces) {
		info.Interfaces = append(info.Interfaces, *ifaces[name])
	}

	info.Routes = parseRoutes(sections["ROUTE"])
	info.DNS = parseDNS(sections["DNS"])

	if len(info.Interfaces) == 0 && len(info.Routes) == 0 && len(info.DNS) == 0 {
		info.Error = "未能获取网络信息（可能不是 Linux 服务器）"
	}
	return info
}

func nonEmptyLines(out string) []string {
	var lines []string
	for _, raw := range strings.Split(out, "\n") {
		if strings.TrimSpace(raw) != "" {
			lines = append(lines, raw)
		}
	}
	return lines
}

func sortedIfaceNames(m map[string]*types.NetInterface) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// parseNetDev parses /proc/net/dev into interface counters.
func parseNetDev(out string) map[string]*types.NetInterface {
	m := map[string]*types.NetInterface{}
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		if name == "" || strings.Contains(name, "|") {
			continue
		}
		fields := strings.Fields(line[idx+1:])
		// 8 个接收字段 + 8 个发送字段
		if len(fields) < 16 {
			continue
		}
		m[name] = &types.NetInterface{
			Name:      name,
			RxBytes:   atoi64(fields[0]),
			RxPackets: atoi64(fields[1]),
			TxBytes:   atoi64(fields[8]),
			TxPackets: atoi64(fields[9]),
			State:     "unknown",
		}
	}
	return m
}

func isIPLinkFormat(lines []string) bool {
	for _, l := range lines {
		if strings.Contains(l, "link/") {
			return true
		}
	}
	return false
}

// ipIfaceName extracts the interface name from an `ip -o` line like
// "2: eth0: <...>" or "2: eth0    inet ...".
func ipIfaceName(line string) string {
	i := strings.Index(line, ":")
	if i < 0 {
		return ""
	}
	rest := strings.TrimSpace(line[i+1:])
	for k, c := range rest {
		if c == ':' || c == ' ' || c == '\t' {
			return rest[:k]
		}
	}
	return rest
}

func ensureIface(m map[string]*types.NetInterface, name string) *types.NetInterface {
	if m[name] == nil {
		m[name] = &types.NetInterface{Name: name, State: "unknown"}
	}
	return m[name]
}

// fieldAfter returns the whitespace-separated token immediately after key.
func fieldAfter(line, key string) (string, bool) {
	i := strings.Index(line, key)
	if i < 0 {
		return "", false
	}
	fields := strings.Fields(line[i+len(key):])
	if len(fields) == 0 {
		return "", false
	}
	return fields[0], true
}

// applyIPLinkLine parses an `ip -o link show` line (state / mtu / mac).
func applyIPLinkLine(ifaces map[string]*types.NetInterface, line string) {
	name := ipIfaceName(line)
	if name == "" {
		return
	}
	iface := ensureIface(ifaces, name)
	if v, ok := fieldAfter(line, "mtu"); ok {
		iface.MTU, _ = strconv.Atoi(v)
	}
	if v, ok := fieldAfter(line, "state"); ok {
		iface.State = strings.ToLower(v)
	}
	if i := strings.Index(line, "link/"); i >= 0 {
		rest := strings.Fields(line[i+len("link/"):])
		if len(rest) >= 2 && (rest[0] == "ether" || rest[0] == "loopback") {
			iface.Mac = rest[1]
		}
	}
}

// applyIPAddrLine parses an `ip -o addr show` line (inet / inet6 addresses).
func applyIPAddrLine(ifaces map[string]*types.NetInterface, line string) {
	name := ipIfaceName(line)
	if name == "" {
		return
	}
	iface := ensureIface(ifaces, name)
	fields := strings.Fields(line)
	for i := 0; i < len(fields)-1; i++ {
		if fields[i] == "inet" || fields[i] == "inet6" {
			iface.Addresses = append(iface.Addresses, fields[i+1])
		}
	}
}

// applyIfconfigLines parses `ifconfig -a` output (fallback when `ip` is absent).
func applyIfconfigLines(ifaces map[string]*types.NetInterface, lines []string) {
	var cur *types.NetInterface
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		indented := strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t")
		if !indented && (strings.Contains(line, "flags=") || strings.Contains(line, "Link encap")) {
			namePart := line
			if i := strings.Index(line, "flags="); i >= 0 {
				namePart = line[:i]
			} else if i := strings.Index(line, "Link encap"); i >= 0 {
				namePart = line[:i]
			}
			name := strings.TrimSpace(strings.TrimSuffix(namePart, ":"))
			if name == "" {
				continue
			}
			cur = ensureIface(ifaces, name)
			if strings.Contains(line, "UP") {
				cur.State = "up"
			} else {
				cur.State = "down"
			}
			if v, ok := fieldAfter(line, "mtu"); ok {
				cur.MTU, _ = strconv.Atoi(v)
			} else if v, ok := fieldAfter(line, "MTU:"); ok {
				cur.MTU, _ = strconv.Atoi(v)
			}
			continue
		}
		if cur == nil {
			continue
		}
		fields := strings.Fields(line)
		for i := 0; i < len(fields); i++ {
			switch fields[i] {
			case "ether", "HWaddr":
				if i+1 < len(fields) {
					cur.Mac = fields[i+1]
				}
			case "inet", "inet6":
				if i+1 < len(fields) {
					cur.Addresses = append(cur.Addresses, fields[i+1])
				}
			default:
				if strings.HasPrefix(fields[i], "addr:") {
					cur.Addresses = append(cur.Addresses, strings.TrimPrefix(fields[i], "addr:"))
				}
			}
		}
	}
}

// parseListeners parses `ss -tulnp` or `netstat -tulnp` output.
func parseListeners(out string) []types.NetListener {
	var list []types.NetListener
	format := ""
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "Netid") {
			format = "ss"
			continue
		}
		if strings.HasPrefix(line, "Proto") {
			format = "netstat"
			continue
		}
		if format == "" {
			continue
		}
		fields := strings.Fields(line)
		switch format {
		case "ss":
			if len(fields) < 5 {
				continue
			}
			pid, proc := "", ""
			if len(fields) >= 7 {
				pid, proc = extractSSProcess(fields[6])
			}
			list = append(list, types.NetListener{
				Proto:   fields[0],
				Address: fields[4],
				PID:     atoi(pid),
				Process: proc,
			})
		case "netstat":
			if len(fields) < 4 {
				continue
			}
			pid, proc := "", ""
			if len(fields) >= 7 {
				pid, proc = splitPIDName(fields[6])
			}
			list = append(list, types.NetListener{
				Proto:   fields[0],
				Address: fields[3],
				PID:     atoi(pid),
				Process: proc,
			})
		}
	}
	return list
}

var ssProcessRe = regexp.MustCompile(`\(\(\s*"([^"]*)"\s*,\s*pid=(\d+)`)

func extractSSProcess(s string) (pid, name string) {
	m := ssProcessRe.FindStringSubmatch(s)
	if m == nil {
		return "", ""
	}
	return m[2], m[1]
}

func splitPIDName(s string) (pid, name string) {
	if i := strings.Index(s, "/"); i >= 0 {
		return s[:i], s[i+1:]
	}
	if _, err := strconv.Atoi(s); err == nil {
		return s, ""
	}
	return "", ""
}

// parseRoutes parses `ip route` or `route -n` / `netstat -rn` output.
func parseRoutes(out string) []types.NetRoute {
	var routes []types.NetRoute
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[0] == "Destination" || strings.HasPrefix(line, "Kernel") {
			continue
		}
		r := types.NetRoute{}
		if strings.Contains(line, " dev ") || strings.Contains(line, " via ") {
			r.Destination = fields[0]
			r.Gateway = fieldAfterValue(fields, "via")
			r.Interface = fieldAfterValue(fields, "dev")
		} else {
			if !strings.Contains(fields[0], ".") {
				continue
			}
			r.Destination = fields[0]
			if len(fields) >= 2 && fields[1] != "0.0.0.0" {
				r.Gateway = fields[1]
			}
			if len(fields) >= 8 {
				r.Interface = fields[7]
			}
		}
		routes = append(routes, r)
	}
	return routes
}

// fieldAfterValue scans fields for key and returns the following field.
func fieldAfterValue(fields []string, key string) string {
	for i := 0; i < len(fields)-1; i++ {
		if fields[i] == key {
			return fields[i+1]
		}
	}
	return ""
}

// parseDNS parses /etc/resolv.conf nameserver lines.
func parseDNS(out string) []string {
	var dns []string
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			dns = append(dns, fields[1])
		}
	}
	return dns
}

func atoi64(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

func (t *TerminalService) watch(s *sshSession) {
	code := 0
	msg := ""
	unexpected := false
	if err := s.sess.Wait(); err != nil {
		var exitErr *xssh.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitStatus()
		} else {
			code = -1
			// 网络中断 / 保活超时 / 客户端被关闭都会走到这里（不是正常退出码）
			unexpected = true
		}
		msg = err.Error()
	}
	s.mu.Lock()
	if s.manual {
		unexpected = false
	}
	cwd := s.lastCwd
	s.mu.Unlock()
	if cwd != "" {
		t.rememberCwd(s.serverKey, cwd)
	}
	// 先冲刷最后一批输出，避免 "terminal:exit" 抢在末尾数据之前到达前端
	s.flushOutput()
	application.Get().Event.Emit("terminal:exit", types.TerminalExit{
		SessionID:  s.id,
		Code:       code,
		Error:      msg,
		Unexpected: unexpected,
	})
	t.removeSession(s.id)
}

// asyncLogWriter 把会话日志写入放到独立协程：flushOutputLocked 持着 outMu，
// 若同步落盘（尤其日志轮转/慢磁盘），会拖慢同一会话的输出事件。
// 队列满时丢弃该条日志，绝不阻塞终端输出。
type asyncLogWriter struct {
	w    *logx.RotatingWriter
	ch   chan string
	done chan struct{}
}

func newAsyncLogWriter(w *logx.RotatingWriter) *asyncLogWriter {
	a := &asyncLogWriter{w: w, ch: make(chan string, 128), done: make(chan struct{})}
	go func() {
		defer close(a.done)
		for s := range a.ch {
			_, _ = a.w.Write([]byte(s))
		}
		_ = a.w.Close()
	}()
	return a
}

// Write enqueues a cleaned log chunk without blocking.
func (a *asyncLogWriter) Write(s string) {
	if a == nil || s == "" {
		return
	}
	select {
	case a.ch <- s:
	default:
	}
}

// Close flushes queued chunks and closes the underlying rotating file.
func (a *asyncLogWriter) Close() {
	if a == nil {
		return
	}
	close(a.ch)
	<-a.done
}

// outputWriter forwards SSH output chunks to the frontend.
type outputWriter struct {
	svc  *TerminalService
	id   string
	sess *sshSession
}

// maxTailBytes 每个会话保留的最近 PTY 输出上限。
const maxTailBytes = 32 * 1024

// 输出合批窗口与触发阈值：小数据等到 16ms 一起发，数据量大则立即发，
// 保证交互式回显不被明显延迟。
const (
	outputFlushInterval = 16 * time.Millisecond
	outputFlushSize     = 64 * 1024
	// maxOutputBuffer 单会话待发送输出上限（超出时丢弃最旧一半，防止内存无限增长）
	maxOutputBuffer = 4 << 20
)

func (w *outputWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.sess.appendTail(p)
	w.sess.scanCwd(p)
	w.sess.enqueueOutput(p)
	return len(p), nil
}

// cwd OSC 序列前缀：ESC ] 7 ; file://
var osc7Prefix = []byte("\x1b]7;file://")

// scanCwd 从终端输出里提取 OSC 7 工作目录上报（ESC ] 7 ; file://host/path BEL
// 或 ST）。序列可能跨数据块，用 1KB 滚动缓冲拼接后再解析。
func (s *sshSession) scanCwd(p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	buf := append(s.cwdBuf, p...)
	if len(buf) > 1024 {
		buf = buf[len(buf)-1024:]
	}
	s.cwdBuf = append(s.cwdBuf[:0], buf...)
	idx := bytes.LastIndex(s.cwdBuf, osc7Prefix)
	if idx < 0 {
		return
	}
	rest := s.cwdBuf[idx+len(osc7Prefix):]
	end := bytes.IndexAny(rest, "\x07\x1b")
	if end < 0 {
		return
	}
	raw := string(rest[:end])
	slash := strings.IndexByte(raw, '/')
	if slash < 0 {
		return
	}
	pth := raw[slash:]
	if dec, err := url.PathUnescape(pth); err == nil {
		pth = dec
	}
	// Windows 盘符路径（OpenSSH + PowerShell 上报 /C:/Users/...）：去掉前导斜杠
	if len(pth) >= 3 && pth[0] == '/' &&
		((pth[1] >= 'a' && pth[1] <= 'z') || (pth[1] >= 'A' && pth[1] <= 'Z')) && pth[2] == ':' {
		pth = pth[1:]
	}
	if pth == "" {
		return
	}
	s.lastCwd = pth
}

// openTerminalLog 按设置打开会话日志（自动落盘 + 按大小轮转）。
func openTerminalLog(opts types.ConnectOptions, id string) *logx.RotatingWriter {
	// 会话日志涉及明文落盘，默认关闭，由用户在设置中显式开启
	if settings.GetString("terminal.logEnabled", "0") != "1" {
		return nil
	}
	dir := strings.TrimSpace(settings.GetString("terminal.logDir", ""))
	if dir == "" {
		dir = logx.DefaultDir()
	}
	maxMB := settings.GetInt("terminal.logMaxMB", 8)
	if maxMB <= 0 {
		maxMB = 8
	}
	keep := settings.GetInt("terminal.logKeep", 5)
	if keep <= 0 {
		keep = 5
	}
	shortID := id
	if len(shortID) > 8 {
		shortID = shortID[len(shortID)-8:]
	}
	host := opts.Host
	if opts.Port > 0 && opts.Port != 22 {
		host = net.JoinHostPort(opts.Host, strconv.Itoa(opts.Port))
	}
	name := fmt.Sprintf("%s@%s_%s_%s", opts.Username, host, time.Now().Format("20060102-150405"), shortID)
	w, err := logx.New(dir, name, int64(maxMB)<<20, keep)
	if err != nil {
		// 开启日志却创建失败（目录不可写等）：记录原因，避免静默不落盘
		log.Printf("创建会话日志失败: %v", err)
		return nil
	}
	_, _ = w.Write([]byte(fmt.Sprintf(
		"# Spark 终端会话日志\n# 时间: %s\n# 服务器: %s@%s:%d\n# 会话: %s\n\n",
		time.Now().Format(time.RFC3339), opts.Username, opts.Host, opts.Port, id)))
	return w
}

// LogDirectory 返回终端会话日志的存放目录（设置里的自定义目录或默认目录）。
func (t *TerminalService) LogDirectory() string {
	if dir := strings.TrimSpace(settings.GetString("terminal.logDir", "")); dir != "" {
		return dir
	}
	return logx.DefaultDir()
}

// validateLogName 校验日志文件名，只允许当前目录下的 .log 文件（防路径穿越）。
func validateLogName(name string) error {
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\\`) || !strings.HasSuffix(name, ".log") {
		return errors.New("日志文件名无效")
	}
	return nil
}

// ListLogs 列出会话日志目录下的日志文件（按修改时间倒序）。
func (t *TerminalService) ListLogs() ([]types.SessionLogFile, error) {
	dir := t.LogDirectory()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []types.SessionLogFile{}, nil
		}
		return nil, err
	}
	out := make([]types.SessionLogFile, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, types.SessionLogFile{
			Name:    e.Name(),
			Size:    fi.Size(),
			ModTime: fi.ModTime(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModTime.After(out[j].ModTime) })
	return out, nil
}

// ReadLog 读取一个会话日志文件的内容（超过 2MB 时只返回末尾 2MB）。
func (t *TerminalService) ReadLog(name string) (string, error) {
	if err := validateLogName(name); err != nil {
		return "", err
	}
	p := filepath.Join(t.LogDirectory(), name)
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	const maxRead = 2 << 20
	if st, err := f.Stat(); err == nil && st.Size() > maxRead {
		if _, err := f.Seek(st.Size()-maxRead, io.SeekStart); err != nil {
			return "", err
		}
		b, err := io.ReadAll(f)
		if err != nil {
			return "", err
		}
		return "…（日志超过 2MB，仅显示末尾部分）\n\n" + string(b), nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxRead))
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(b), ""), nil
}

// DeleteLog 删除一个会话日志文件。
func (t *TerminalService) DeleteLog(name string) error {
	if err := validateLogName(name); err != nil {
		return err
	}
	return os.Remove(filepath.Join(t.LogDirectory(), name))
}

// appendTail keeps a bounded copy of the most recent PTY output using a fixed
// ring buffer (constant work per write, old bytes are simply overwritten).
func (s *sshSession) appendTail(p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tailRing == nil {
		s.tailRing = make([]byte, maxTailBytes)
	}
	if len(p) >= maxTailBytes {
		copy(s.tailRing, p[len(p)-maxTailBytes:])
		s.tailPos = 0
		s.tailLen = maxTailBytes
		return
	}
	n := copy(s.tailRing[s.tailPos:], p)
	if n < len(p) {
		copy(s.tailRing, p[n:])
	}
	s.tailPos = (s.tailPos + len(p)) % maxTailBytes
	if s.tailLen < maxTailBytes {
		s.tailLen += len(p)
		if s.tailLen > maxTailBytes {
			s.tailLen = maxTailBytes
		}
	}
}

// tailBytes returns the buffered tail in chronological order.
func (s *sshSession) tailBytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tailLen == 0 {
		return nil
	}
	out := make([]byte, s.tailLen)
	if s.tailLen < maxTailBytes {
		copy(out, s.tailRing[:s.tailPos])
		return out
	}
	n := copy(out, s.tailRing[s.tailPos:])
	copy(out[n:], s.tailRing[:s.tailPos])
	return out
}

// enqueueOutput buffers output and flushes it on a short timer or once the
// buffer grows large, so the frontend receives fewer, bigger events.
func (s *sshSession) enqueueOutput(p []byte) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if s.outClosed {
		return
	}
	s.outBuf = append(s.outBuf, p...)
	// 极端场景（前端长时间卡顿 / 事件发送受阻）下限制缓冲上限，丢弃最旧
	// 一半数据而不是让内存无限增长
	if len(s.outBuf) > maxOutputBuffer {
		keep := maxOutputBuffer / 2
		copy(s.outBuf, s.outBuf[len(s.outBuf)-keep:])
		s.outBuf = s.outBuf[:keep]
	}
	if len(s.outBuf) >= outputFlushSize {
		s.flushOutputLocked()
	} else if s.outTimer == nil {
		s.outTimer = time.AfterFunc(outputFlushInterval, s.onOutputTimer)
	}
}

func (s *sshSession) onOutputTimer() {
	s.outMu.Lock()
	s.outTimer = nil
	s.flushOutputLocked()
	s.outMu.Unlock()
}

// flushOutputLocked emits the pending buffer as one event. Caller holds outMu
// so events for a session stay ordered.
func (s *sshSession) flushOutputLocked() {
	if s.outTimer != nil {
		s.outTimer.Stop()
		s.outTimer = nil
	}
	if len(s.outBuf) == 0 {
		return
	}
	data := string(s.outBuf)
	s.outBuf = s.outBuf[:0]
	if s.logW != nil {
		if clean := stripANSI(data); clean != "" {
			s.logW.Write(clean)
		}
	}
	application.Get().Event.Emit("terminal:output", types.TerminalOutput{
		SessionID: s.id,
		Data:      data,
	})
}

// flushOutput flushes any pending output immediately (e.g. right before the
// exit event, so the final bytes are not reordered after "terminal:exit").
func (s *sshSession) flushOutput() {
	s.outMu.Lock()
	s.flushOutputLocked()
	s.outMu.Unlock()
}

// RecentOutput returns the tail of a session's PTY output with ANSI escape
// sequences and carriage-return overwrites resolved, so it reads as plain
// text. The terminal AI agent uses it as context: without it, "帮我看看这个
// 报错" is unanswerable, because the agent only ever sees its own exec channel.
func RecentOutput(id string, maxBytes int) string {
	if global == nil {
		return ""
	}
	s := global.get(id)
	if s == nil {
		return ""
	}
	raw := string(s.tailBytes())
	if raw == "" {
		return ""
	}
	clean := stripANSI(raw)
	if maxBytes > 0 && len(clean) > maxBytes {
		clean = tailUTF8(clean, maxBytes)
	}
	return strings.TrimSpace(clean)
}

// ansiRe 匹配 CSI / OSC / 单字符转义序列（终端着色、光标移动、标题设置等）。
var ansiRe = regexp.MustCompile(
	"\x1b\\[[0-9;?]*[ -/]*[@-~]" + // CSI ... 终止符
		"|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)" + // OSC ... BEL / ST
		"|\x1b[@-Z\\\\-_]", // 其它单字符转义
)

// stripANSI 去掉 ANSI 控制序列，并把 \r 覆盖（进度条刷新）折叠成最终内容。
func stripANSI(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\x00", "")
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		if idx := strings.LastIndexByte(ln, '\r'); idx >= 0 {
			lines[i] = ln[idx+1:]
		}
	}
	return strings.Join(lines, "\n")
}

// rememberCwd 记录某服务器最近的工作目录。
func (t *TerminalService) rememberCwd(serverKey, cwd string) {
	if serverKey == "" || cwd == "" {
		return
	}
	t.cwdMu.Lock()
	if t.lastCwd == nil {
		t.lastCwd = make(map[string]string)
	}
	t.lastCwd[serverKey] = cwd
	t.cwdMu.Unlock()
}

// lastCwdFor 返回某服务器最近的工作目录（没有记录时为空）。
func (t *TerminalService) lastCwdFor(serverKey string) string {
	if serverKey == "" {
		return ""
	}
	t.cwdMu.Lock()
	defer t.cwdMu.Unlock()
	return t.lastCwd[serverKey]
}

func (t *TerminalService) ensureSessions() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sessions == nil {
		t.sessions = make(map[string]*sshSession)
	}
}

func (t *TerminalService) ensureTunnels() {
	t.tunnelMu.Lock()
	defer t.tunnelMu.Unlock()
	if t.tunnels == nil {
		t.tunnels = make(map[string]*sshTunnel)
	}
}

func (t *TerminalService) ensure() {
	t.ensureSessions()
	t.ensureTunnels()
}

func (t *TerminalService) get(id string) *sshSession {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.sessions[id]
}

func (t *TerminalService) removeSession(id string) {
	t.mu.Lock()
	s, ok := t.sessions[id]
	if ok {
		delete(t.sessions, id)
	}
	t.mu.Unlock()
	if ok {
		s.close()
		// 会话关闭时一并关闭其所有端口转发 / SOCKS5 隧道
		t.closeTunnelsFor(id)
		if sessionClosedHook != nil {
			sessionClosedHook(id)
		}
	}
}

func (s *sshSession) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *sshSession) close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	s.outMu.Lock()
	s.outClosed = true
	s.flushOutputLocked()
	if s.logW != nil {
		s.logW.Close()
		s.logW = nil
	}
	s.outMu.Unlock()
	s.kaOnce.Do(func() { close(s.stopKA) })
	s.kaWg.Wait()
	if s.client == nil {
		return nil
	}
	return s.client.Close()
}
