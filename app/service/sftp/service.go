// Package sftp implements SFTP file operations exposed to the frontend
// as a Wails service. Upload/Download support directories (recursive)
// and resuming interrupted transfers.
package sftp

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"spark/app/service/fileutil"
	"spark/app/service/settings"
	"spark/app/service/sshconn"
	"spark/app/service/sshlib"
	"spark/app/service/transferctl"
	"spark/app/service/types"

	sftplib "github.com/pkg/sftp"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// SFTPFileService manages SFTP sessions for remote file operations.
type SFTPFileService struct {
	mu       sync.RWMutex
	sessions map[string]*sftpSession
	// searches 保存进行中的搜索，供 CancelSearch 置取消标记（key 为前端生成的 searchId）
	searches sync.Map
}

type sftpSession struct {
	id     string
	client *sshlib.Client
	sftp   *sftplib.Client
	// 连接端点信息：服务器间直传时用于判断源与目标是否同一台机器
	host string
	port int
	user string

	stopKA chan struct{}
	kaOnce sync.Once
	kaWg   sync.WaitGroup

	// 服务端工具探测（GNU find / grep），每个连接只探测一次
	toolOnce sync.Once
	hasFind  bool
	hasGrep  bool

	// ctls 记录本会话上进行中的可暂停传输：断开连接时先取消它们，
	// 避免暂停中的传输永远卡在 transferctl.Wait() 上（goroutine 泄漏）。
	ctlMu sync.Mutex
	ctls  map[*transferctl.Control]struct{}
}

// trackCtl 登记一个传输控制块，返回注销函数。
func (sess *sftpSession) trackCtl(c *transferctl.Control) func() {
	if c == nil {
		return func() {}
	}
	sess.ctlMu.Lock()
	if sess.ctls == nil {
		sess.ctls = make(map[*transferctl.Control]struct{})
	}
	sess.ctls[c] = struct{}{}
	sess.ctlMu.Unlock()
	return func() {
		sess.ctlMu.Lock()
		delete(sess.ctls, c)
		sess.ctlMu.Unlock()
	}
}

// cancelCtls 取消本会话所有进行中的传输（唤醒暂停等待中的读写循环）。
func (sess *sftpSession) cancelCtls() {
	sess.ctlMu.Lock()
	for c := range sess.ctls {
		c.Cancel()
	}
	sess.ctlMu.Unlock()
}

// ServiceName implements application.ServiceName.
func (s *SFTPFileService) ServiceName() string { return "SFTPFileService" }

// transferRegistry 跟踪可暂停/取消的上传下载任务（按前端传入的 taskID）。
var transferRegistry = transferctl.NewRegistry()

// PauseTransfer 暂停指定任务的传输（在当前读写循环处阻塞等待继续）。
// 返回 false 表示后端没有找到对应的活动任务（可能已结束）。
func (s *SFTPFileService) PauseTransfer(taskID string) bool { return transferRegistry.Pause(taskID) }

// ResumeTransfer 继续被暂停的传输任务。
func (s *SFTPFileService) ResumeTransfer(taskID string) bool { return transferRegistry.Resume(taskID) }

// CancelTransfer 取消指定任务的传输（正在传输的文件立即中断，已传部分保留可供断点续传）。
func (s *SFTPFileService) CancelTransfer(taskID string) bool { return transferRegistry.Cancel(taskID) }

// ReleaseTransfer 释放任务控制块（批次结束后调用，避免注册表累积）。
func (s *SFTPFileService) ReleaseTransfer(taskID string) { transferRegistry.Release(taskID) }

// Connect dials a new SSH connection and opens the SFTP subsystem.
// It returns the new session id.
func (s *SFTPFileService) Connect(opts types.ConnectOptions) (string, error) {
	if strings.TrimSpace(opts.Host) == "" {
		return "", errors.New("主机地址不能为空")
	}
	if opts.Port <= 0 || opts.Port > 65535 {
		opts.Port = 22
	}
	opts = sshconn.Resolve(opts)

	client, err := sshlib.Dial(opts)
	if err != nil {
		if werr := sshlib.AsHostKeyError(err); werr != nil {
			return "", werr
		}
		return "", fmt.Errorf("SSH 连接失败: %w", err)
	}

	sf, err := sftplib.NewClient(client.Client)
	if err != nil {
		client.Close()
		return "", fmt.Errorf("初始化 SFTP 失败: %w", err)
	}

	id := opts.SessionID
	if id == "" {
		id = types.NewID()
	}

	sess := &sftpSession{
		id: id, client: client, sftp: sf, stopKA: make(chan struct{}),
		host: opts.Host, port: opts.Port, user: opts.Username,
	}

	s.ensure()
	s.mu.Lock()
	s.sessions[id] = sess
	s.mu.Unlock()

	// 保活：定期发送 SSH keepalive；连接死亡时通知前端并清理会话（间隔可在设置中调整）
	if ka := settings.GetInt("keepalive.interval", 20); ka > 0 {
		sess.kaWg.Add(1)
		go func() {
			defer sess.kaWg.Done()
			sshlib.KeepAliveLoop(sess.stopKA, func() error {
				_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
				return err
			}, time.Duration(ka)*time.Second, 10*time.Second, 3, func() {
				application.Get().Event.Emit("session:closed", types.SessionClosed{
					SessionID: id,
					Type:      "sftp",
					Reason:    "连接已断开",
				})
				// Disconnect 会等待 kaWg（含当前保活协程）退出，必须异步调用，
				// 否则保活协程等待自己退出导致死锁，连接句柄永远不关闭。
				go func() { _ = s.Disconnect(id) }()
			})
		}()
	}

	// Note: SFTP has no server-side "current directory"; the frontend
	// navigates to opts.DefaultDir itself after connecting.
	return id, nil
}

// Disconnect closes an SFTP session.
func (s *SFTPFileService) Disconnect(id string) error {
	s.mu.Lock()
	sess, ok := s.sessions[id]
	if ok {
		delete(s.sessions, id)
	}
	s.mu.Unlock()
	if !ok {
		return nil
	}
	sess.kaOnce.Do(func() { close(sess.stopKA) })
	sess.kaWg.Wait()
	// 取消进行中 / 暂停中的传输，唤醒阻塞在暂停等待上的读写循环
	sess.cancelCtls()
	_ = sess.sftp.Close()
	return sess.client.Close()
}

// Home returns the remote current directory.
func (s *SFTPFileService) Home(id string) (string, error) {
	sess, err := s.get(id)
	if err != nil {
		return "", err
	}
	return sess.sftp.Getwd()
}

// List returns the entries of a remote directory.
func (s *SFTPFileService) List(id, remotePath string) ([]types.FileEntry, error) {
	sess, err := s.get(id)
	if err != nil {
		return nil, err
	}
	if remotePath == "" {
		remotePath, err = sess.sftp.Getwd()
		if err != nil {
			return nil, err
		}
	}
	infos, err := sess.sftp.ReadDir(remotePath)
	if err != nil {
		return nil, err
	}
	entries := make([]types.FileEntry, 0, len(infos))
	for _, fi := range infos {
		// 隐藏原子写残留的临时文件（断线等异常情况下可能遗留）
		if isSparkTempName(fi.Name()) {
			continue
		}
		e := types.FileEntry{
			Name:    fi.Name(),
			Path:    path.Join(remotePath, fi.Name()),
			Size:    fi.Size(),
			Mode:    fi.Mode().String(),
			ModTime: fi.ModTime(),
			IsDir:   fi.IsDir(),
			Symlink: fi.Mode()&os.ModeSymlink != 0,
		}
		entries = append(entries, e)
	}
	// 软链接需要额外 ReadLink + Stat 两次往返，条目多时并行解析
	const maxLinkProbes = 8
	sem := make(chan struct{}, maxLinkProbes)
	var wg sync.WaitGroup
	for i := range entries {
		if !entries[i].Symlink {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			e := &entries[i]
			if target, err := sess.sftp.ReadLink(e.Path); err == nil {
				e.LinkTarget = target
			}
			if st, err := sess.sftp.Stat(e.Path); err == nil {
				e.IsDir = st.IsDir()
			}
		}(i)
	}
	wg.Wait()
	// 目录在前、文件在后，同类按名称自然排序（与本地面板、编辑器目录树一致）
	fileutil.SortEntries(entries)
	return entries, nil
}

// Stat returns information about a remote path.
func (s *SFTPFileService) Stat(id, remotePath string) (*types.FileEntry, error) {
	sess, err := s.get(id)
	if err != nil {
		return nil, err
	}
	fi, err := sess.sftp.Stat(remotePath)
	if err != nil {
		return nil, err
	}
	e := s.toFileEntry(sess.sftp, path.Dir(remotePath), fi)
	e.Path = remotePath
	return &e, nil
}

// Mkdir creates a remote directory (including missing parents).
func (s *SFTPFileService) Mkdir(id, remotePath string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	return ensureRemoteDir(sess.sftp, remotePath)
}

// Rename renames or moves a remote path.
func (s *SFTPFileService) Rename(id, oldPath, newPath string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	return sess.sftp.Rename(oldPath, newPath)
}

// Remove deletes a remote file or directory (recursively).
func (s *SFTPFileService) Remove(id, remotePath string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	return removeRemote(sess.sftp, remotePath)
}

// Chmod changes the permission mode of a remote path.
func (s *SFTPFileService) Chmod(id, remotePath string, mode uint32) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	return sess.sftp.Chmod(remotePath, os.FileMode(mode).Perm())
}

// ChmodRecursive changes the permission mode of a remote path and, when
// recursive is true, of every descendant (directories and files).
func (s *SFTPFileService) ChmodRecursive(id, remotePath string, mode uint32, recursive bool) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	perm := os.FileMode(mode).Perm()
	if !recursive {
		return sess.sftp.Chmod(remotePath, perm)
	}
	return chmodRemoteTree(sess.sftp, remotePath, perm)
}

func chmodRemoteTree(cl *sftplib.Client, p string, perm os.FileMode) error {
	if err := cl.Chmod(p, perm); err != nil {
		return err
	}
	fi, err := cl.Stat(p)
	if err != nil || !fi.IsDir() {
		return nil
	}
	entries, err := cl.ReadDir(p)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			if err := cl.Chmod(path.Join(p, e.Name()), perm); err != nil {
				return err
			}
			continue
		}
		if err := chmodRemoteTree(cl, path.Join(p, e.Name()), perm); err != nil {
			return err
		}
	}
	return nil
}

// ListUsers returns the accounts defined in /etc/passwd (root first, then by
// uid), used by the permission dialog's owner picker.
func (s *SFTPFileService) ListUsers(id string) ([]types.OSUser, error) {
	sess, err := s.get(id)
	if err != nil {
		return nil, err
	}
	return readPasswdUsers(sess.sftp)
}

// Owner returns the uid/gid and their resolved names for a remote path.
func (s *SFTPFileService) Owner(id, remotePath string) (types.FileOwner, error) {
	sess, err := s.get(id)
	if err != nil {
		return types.FileOwner{}, err
	}
	fi, err := sess.sftp.Stat(remotePath)
	if err != nil {
		return types.FileOwner{}, err
	}
	st, ok := fi.Sys().(*sftplib.FileStat)
	if !ok {
		return types.FileOwner{}, errors.New("服务器未返回所有者信息")
	}
	owner := types.FileOwner{UID: int(st.UID), GID: int(st.GID)}
	if users, err := readPasswdUsers(sess.sftp); err == nil {
		for _, u := range users {
			if u.UID == owner.UID {
				owner.User = u.Name
				break
			}
		}
	}
	if names := readGroupNames(sess.sftp); names != nil {
		if name, ok := names[owner.GID]; ok {
			owner.Group = name
		}
	}
	if owner.User == "" {
		owner.User = strconv.Itoa(owner.UID)
	}
	if owner.Group == "" {
		owner.Group = strconv.Itoa(owner.GID)
	}
	return owner, nil
}

// Chown changes the owner and group of a remote path; pass -1 to keep the
// current uid or gid. When recursive is true the whole subtree is updated.
func (s *SFTPFileService) Chown(id, remotePath string, uid, gid int, recursive bool) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	if uid < 0 && gid < 0 {
		return nil
	}
	if err := sess.sftp.Chown(remotePath, uid, gid); err != nil {
		return fmt.Errorf("修改所有者失败（需要 root 权限）：%w", err)
	}
	if !recursive {
		return nil
	}
	return chownRemoteTree(sess.sftp, remotePath, uid, gid)
}

func chownRemoteTree(cl *sftplib.Client, p string, uid, gid int) error {
	fi, err := cl.Stat(p)
	if err != nil || !fi.IsDir() {
		return nil
	}
	entries, err := cl.ReadDir(p)
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := path.Join(p, e.Name())
		if err := cl.Chown(child, uid, gid); err != nil {
			return err
		}
		if e.IsDir() {
			if err := chownRemoteTree(cl, child, uid, gid); err != nil {
				return err
			}
		}
	}
	return nil
}

// readPasswdUsers parses /etc/passwd over SFTP (no shell required).
func readPasswdUsers(cl *sftplib.Client) ([]types.OSUser, error) {
	raw, err := readRemoteTextFile(cl, "/etc/passwd", 1<<20)
	if err != nil {
		return nil, fmt.Errorf("读取 /etc/passwd 失败：%w", err)
	}
	groups := readGroupNames(cl)
	users := make([]types.OSUser, 0, 32)
	seen := make(map[int]bool)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) < 4 {
			continue
		}
		uid, err1 := strconv.Atoi(parts[2])
		gid, err2 := strconv.Atoi(parts[3])
		if err1 != nil || err2 != nil || seen[uid] {
			continue
		}
		seen[uid] = true
		users = append(users, types.OSUser{Name: parts[0], UID: uid, GID: gid, Group: groups[gid]})
	}
	sort.SliceStable(users, func(i, j int) bool {
		// root 置顶，其余按 uid 升序
		if (users[i].UID == 0) != (users[j].UID == 0) {
			return users[i].UID == 0
		}
		if users[i].UID != users[j].UID {
			return users[i].UID < users[j].UID
		}
		return users[i].Name < users[j].Name
	})
	return users, nil
}

// readGroupNames parses /etc/group into gid -> name (empty on failure).
func readGroupNames(cl *sftplib.Client) map[int]string {
	raw, err := readRemoteTextFile(cl, "/etc/group", 1<<20)
	if err != nil {
		return nil
	}
	names := make(map[int]string)
	for _, line := range strings.Split(raw, "\n") {
		parts := strings.Split(strings.TrimSpace(line), ":")
		if len(parts) < 3 {
			continue
		}
		gid, err := strconv.Atoi(parts[2])
		if err != nil {
			continue
		}
		if _, ok := names[gid]; !ok {
			names[gid] = parts[0]
		}
	}
	return names
}

func readRemoteTextFile(cl *sftplib.Client, p string, limit int64) (string, error) {
	f, err := cl.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > limit {
		return "", errors.New("文件过大")
	}
	return string(data), nil
}

// Copy copies a remote file or directory (recursively) to a new remote path.
// The destination parent directories are created when missing.
// Byte progress is reported as op "copy" so the UI can show it like uploads.
func (s *SFTPFileService) Copy(id, srcPath, dstPath string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	transferctl.RefreshSpeedLimit()
	total := int64(0)
	if fi, statErr := sess.sftp.Stat(srcPath); statErr == nil {
		if fi.IsDir() {
			total = scanRemoteTree(sess.sftp, srcPath).total
		} else {
			total = fi.Size()
		}
	}
	counter := &transferCounter{id: id, op: "copy", name: path.Base(dstPath), total: total}
	return copyRemote(sess.sftp, srcPath, dstPath, counter)
}

func copyRemote(cl *sftplib.Client, src, dst string, counter *transferCounter) error {
	fi, err := cl.Stat(src)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		if err := copyRemoteFile(cl, src, dst, fi.Mode().Perm(), counter); err != nil {
			return err
		}
		return nil
	}
	if err := ensureRemoteDir(cl, dst); err != nil {
		return err
	}
	entries, err := cl.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := copyRemote(cl, path.Join(src, e.Name()), path.Join(dst, e.Name()), counter); err != nil {
			return err
		}
	}
	_ = cl.Chmod(dst, fi.Mode().Perm())
	return nil
}

func copyRemoteFile(cl *sftplib.Client, src, dst string, perm os.FileMode, counter *transferCounter) error {
	if err := ensureRemoteDir(cl, path.Dir(dst)); err != nil {
		return err
	}
	in, err := cl.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := cl.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, &progressReader{r: in, c: counter}); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = cl.Chmod(dst, perm)
	return nil
}

// Archive compresses a remote file or directory into a .tar.gz at dstPath,
// using the server's tar (both are present on virtually every Linux/macOS).
func (s *SFTPFileService) Archive(id, srcPath, dstPath string) error {
	return s.ArchiveMany(id, []string{srcPath}, dstPath)
}

// ArchiveMany 把同一目录下的多个条目压缩进同一个 .tar.gz 归档。
func (s *SFTPFileService) ArchiveMany(id string, srcPaths []string, dstPath string) error {
	if len(srcPaths) == 0 {
		return errors.New("未选择要压缩的条目")
	}
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	dir := path.Dir(srcPaths[0])
	bases := make([]string, 0, len(srcPaths))
	for _, p := range srcPaths {
		if path.Dir(p) != dir {
			return errors.New("仅支持压缩当前目录中的条目")
		}
		base := path.Base(p)
		if base == "" || base == "." || base == ".." || base == "/" {
			return errors.New("无效的条目路径")
		}
		if _, err := sess.sftp.Lstat(p); err != nil {
			return fmt.Errorf("无法访问 %s: %w", base, err)
		}
		bases = append(bases, shQuote(base))
	}
	if err := ensureRemoteDir(sess.sftp, path.Dir(dstPath)); err != nil {
		return err
	}
	if _, statErr := sess.sftp.Stat(dstPath); statErr == nil {
		return fmt.Errorf("目标已存在：%s", dstPath)
	}
	cmd := fmt.Sprintf("tar -czf %s -C %s %s", shQuote(dstPath), shQuote(dir), strings.Join(bases, " "))
	if err := runRemoteCommand(sess.client, cmd); err != nil {
		_ = sess.sftp.Remove(dstPath)
		return err
	}
	return nil
}

// Extract unpacks a remote archive into dstDir. Supported formats: zip, tar,
// tar.gz/tgz, tar.bz2/tbz2/tbz, tar.xz/txz. The destination is created when
// missing; unzip is required on the server for .zip archives.
func (s *SFTPFileService) Extract(id, archivePath, dstDir string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	lower := strings.ToLower(archivePath)
	quotedArchive := shQuote(archivePath)
	quotedDst := shQuote(dstDir)
	var cmd string
	switch {
	case strings.HasSuffix(lower, ".zip"):
		if err := runRemoteCommand(sess.client, "command -v unzip >/dev/null 2>&1"); err != nil {
			return errors.New("服务器未安装 unzip，无法解压 .zip；可先解压为 tar.gz 再试")
		}
		cmd = fmt.Sprintf("mkdir -p %s && unzip -q -o %s -d %s", quotedDst, quotedArchive, quotedDst)
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		cmd = fmt.Sprintf("mkdir -p %s && tar -xzf %s -C %s", quotedDst, quotedArchive, quotedDst)
	case strings.HasSuffix(lower, ".tar.bz2") || strings.HasSuffix(lower, ".tbz2") || strings.HasSuffix(lower, ".tbz"):
		cmd = fmt.Sprintf("mkdir -p %s && tar -xjf %s -C %s", quotedDst, quotedArchive, quotedDst)
	case strings.HasSuffix(lower, ".tar.xz") || strings.HasSuffix(lower, ".txz"):
		cmd = fmt.Sprintf("mkdir -p %s && tar -xJf %s -C %s", quotedDst, quotedArchive, quotedDst)
	case strings.HasSuffix(lower, ".tar"):
		cmd = fmt.Sprintf("mkdir -p %s && tar -xf %s -C %s", quotedDst, quotedArchive, quotedDst)
	default:
		return errors.New("不支持的压缩格式")
	}
	return runRemoteCommand(sess.client, cmd)
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// runRemoteCommand executes cmd on the server and returns stderr on failure.
func runRemoteCommand(client *sshlib.Client, cmd string) error {
	_, err := runRemoteCommandOutput(client, cmd)
	return err
}

// runRemoteCommandOutput 执行远端命令并返回标准输出（失败时返回 stderr 文本）。
func runRemoteCommandOutput(client *sshlib.Client, cmd string) (string, error) {
	if client == nil {
		return "", errors.New("SSH 会话不可用")
	}
	sess, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("创建 SSH 会话失败: %w", err)
	}
	defer sess.Close()
	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr
	if err := sess.Run(cmd); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}

// Replace replaces every content match of pattern in files under dir,
// returning how many files and occurrences were changed.
func (s *SFTPFileService) Replace(id, dir, pattern, replacement, mode string, opts types.SearchOptions) (types.ReplaceResult, error) {
	sess, err := s.get(id)
	if err != nil {
		return types.ReplaceResult{}, err
	}
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return types.ReplaceResult{}, errors.New("请输入搜索关键字")
	}
	if !strings.EqualFold(mode, "content") {
		return types.ReplaceResult{}, errors.New("仅内容搜索支持替换")
	}
	if err := fileutil.ValidateContentPattern(pattern, opts.CaseSensitive, opts.UseRegex); err != nil {
		return types.ReplaceResult{}, err
	}
	if dir == "" {
		if dir, err = sess.sftp.Getwd(); err != nil {
			return types.ReplaceResult{}, err
		}
	}
	excludes := fileutil.CompileExcludes(opts.Exclude)
	res := types.ReplaceResult{}
	w := sess.sftp.Walk(dir)
	for w.Step() {
		if w.Err() != nil {
			continue
		}
		p := w.Path()
		if p == dir {
			continue
		}
		info := w.Stat()
		name := path.Base(p)
		if fileutil.MatchesExclude(excludes, p, name) {
			if info.IsDir() {
				w.SkipDir()
			}
			continue
		}
		if info.IsDir() || info.Size() <= 0 || info.Size() > fileutil.MaxContentSearchSize {
			continue
		}
		f, oerr := sess.sftp.Open(p)
		if oerr != nil {
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(f, fileutil.MaxContentSearchSize+1))
		_ = f.Close()
		if rerr != nil || int64(len(data)) > fileutil.MaxContentSearchSize || fileutil.IsBinary(data) {
			continue
		}
		out, n, cerr := fileutil.ReplaceAllContent(data, pattern, replacement, opts.CaseSensitive, opts.UseRegex)
		if cerr != nil {
			return types.ReplaceResult{}, cerr
		}
		if n == 0 {
			continue
		}
		if werr := s.WriteFile(id, p, string(out)); werr != nil {
			return types.ReplaceResult{}, werr
		}
		res.Files++
		res.Occurrences += n
	}
	return res, nil
}

// ReadFile reads a remote text file for the built-in editor, enforcing a size
// limit and rejecting binary content.
func (s *SFTPFileService) ReadFile(id, remotePath string) (string, error) {
	sess, err := s.get(id)
	if err != nil {
		return "", err
	}
	f, err := sess.sftp.Open(remotePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, fileutil.MaxEditSize+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > fileutil.MaxEditSize {
		return "", fmt.Errorf("文件过大（超过 %d MB），无法在编辑器中打开", fileutil.MaxEditSize>>20)
	}
	if fileutil.IsBinary(data) {
		return "", errors.New("该文件为二进制文件，无法用文本编辑器打开")
	}
	return string(data), nil
}

// ReadBinary reads a remote file and returns its content as base64 (used by
// the image/PDF preview), capped at fileutil.MaxPreviewSize.
func (s *SFTPFileService) ReadBinary(id, remotePath string) (string, error) {
	sess, err := s.get(id)
	if err != nil {
		return "", err
	}
	f, err := sess.sftp.Open(remotePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, fileutil.MaxPreviewSize+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > fileutil.MaxPreviewSize {
		return "", fmt.Errorf("文件过大（超过 %d MB），无法预览", fileutil.MaxPreviewSize>>20)
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// resolveRemoteSymlink 沿 SFTP 符号链接解析出最终真实路径（最多 8 层）。
// 原子写必须落到链接目标上，否则 rename 会把软链本身替换成普通文件
// （例如 /etc/nginx/sites-enabled/* 这类软链配置会被破坏）。
func resolveRemoteSymlink(cl *sftplib.Client, p string) string {
	cur := p
	for i := 0; i < 8; i++ {
		fi, err := cl.Lstat(cur)
		if err != nil || fi.Mode()&os.ModeSymlink == 0 {
			return cur
		}
		target, err := cl.ReadLink(cur)
		if err != nil || target == "" {
			return cur
		}
		if !path.IsAbs(target) {
			target = path.Join(path.Dir(cur), target)
		}
		cur = path.Clean(target)
	}
	return cur
}

// WriteFile saves a remote text file atomically: writes to a temp file in the
// same directory then renames it over the target, so a dropped connection or
// partial write never truncates the original file to empty.
func (s *SFTPFileService) WriteFile(id, remotePath, content string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	realPath := resolveRemoteSymlink(sess.sftp, remotePath)
	perm := os.FileMode(0o644)
	if st, statErr := sess.sftp.Stat(realPath); statErr == nil {
		perm = st.Mode().Perm()
	}
	tmpPath := path.Join(path.Dir(realPath), fmt.Sprintf(".%s.spark-tmp-%d", path.Base(realPath), time.Now().UnixNano()))
	f, err := sess.sftp.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = f.Close()
			_ = sess.sftp.Remove(tmpPath)
		}
	}()
	if _, err := f.Write([]byte(content)); err != nil {
		return fmt.Errorf("写入临时文件失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}
	_ = sess.sftp.Chmod(tmpPath, perm)
	// 优先用 posix-rename（原子覆盖）；不支持该扩展的服务器退回标准 Rename。
	// 两者都失败时直接报错并删除临时文件，绝不先删除原文件再改名——否则
	// 第二步失败会同时丢掉原文件和临时文件。
	if err := sess.sftp.PosixRename(tmpPath, realPath); err != nil {
		if err2 := sess.sftp.Rename(tmpPath, realPath); err2 != nil {
			return fmt.Errorf("替换目标文件失败: %w", err2)
		}
	}
	committed = true
	return nil
}

// Upload copies a local file or directory (recursively) to the remote path.
// Interrupted file transfers are resumed from the remote file size.
// taskID 非空时可被 PauseTransfer / ResumeTransfer / CancelTransfer 控制。
func (s *SFTPFileService) Upload(id, localPath, remotePath, taskID string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	transferctl.RefreshSpeedLimit()
	ctl := transferRegistry.Register(taskID)
	untrackCtl := sess.trackCtl(ctl)
	defer untrackCtl()
	fi, err := os.Stat(localPath)
	if err != nil {
		return err
	}
	if err := ctl.Wait(); err != nil {
		return err
	}
	if fi.IsDir() {
		// 一次遍历同时得到总大小和各级目录列表，上传时不再重复读目录
		plan := scanLocalTree(localPath)
		counter := &transferCounter{
			id:    id,
			op:    "upload",
			name:  path.Base(remotePath),
			total: plan.total,
			ctl:   ctl,
		}
		return s.uploadDir(sess, localPath, remotePath, counter, plan)
	}
	return s.uploadFile(sess, localPath, remotePath, nil, ctl)
}

// sftpDirWorkers 目录上传/下载时并发传输文件的 worker 数（SFTP 多路复用连接，
// 适当并发可显著提升大量小文件的吞吐；FTP 单连接不支持并发，保持串行）。
const sftpDirWorkers = 4

// uploadDir uploads a directory tree. All files in the tree share one counter
// and its grand total, so progress moves 0→100% across the whole directory
// instead of resetting for every file. 文件上传由固定数量的 worker 并发执行。
func (s *SFTPFileService) uploadDir(sess *sftpSession, localDir, remoteDir string, counter *transferCounter, plan *localPlan) error {
	cl := sess.sftp
	type fileJob struct{ local, remote string }
	jobs := make(chan fileJob, 32)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var errOnce sync.Once
	var firstErr error
	fail := func(err error) {
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	var wg sync.WaitGroup
	for i := 0; i < sftpDirWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if ctx.Err() != nil {
					continue
				}
				if err := s.uploadFile(sess, j.local, j.remote, counter, counter.ctl); err != nil {
					fail(err)
				}
			}
		}()
	}

	// 遍历目录树（创建远程目录）并把文件投递给 worker
	var walk func(localDir, remoteDir string) error
	walk = func(localDir, remoteDir string) error {
		entries, ok := plan.dirs[localDir]
		if !ok {
			var err error
			entries, err = os.ReadDir(localDir)
			if err != nil {
				return err
			}
		}
		if err := ensureRemoteDir(cl, remoteDir); err != nil {
			return err
		}
		for _, e := range entries {
			if err := counter.wait(); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			lp := filepath.Join(localDir, e.Name())
			rp := path.Join(remoteDir, e.Name())
			if e.IsDir() {
				if err := walk(lp, rp); err != nil {
					return err
				}
				continue
			}
			select {
			case jobs <- fileJob{local: lp, remote: rp}:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	if err := walk(localDir, remoteDir); err != nil {
		fail(err)
	}
	close(jobs)
	wg.Wait()
	return firstErr
}

// uploadFile uploads one file. A nil counter means a standalone transfer
// (progress is reported per file); directory transfers pass a shared counter.
func (s *SFTPFileService) uploadFile(sess *sftpSession, localPath, remotePath string, counter *transferCounter, ctl *transferctl.Control) error {
	cl := sess.sftp
	id := sess.id
	local, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer local.Close()

	// uploadDir 已确保目录存在，只有单文件上传才需要在这里补建父目录
	if counter == nil {
		if err := ensureRemoteDir(cl, path.Dir(remotePath)); err != nil {
			return err
		}
	}

	total := int64(0)
	var localMtime time.Time
	if st, err := local.Stat(); err == nil {
		total = st.Size()
		localMtime = st.ModTime()
	}
	if counter == nil {
		counter = &transferCounter{id: id, op: "upload", name: path.Base(remotePath), total: total, ctl: ctl}
	} else if counter.ctl == nil {
		counter.ctl = ctl
	}
	if err := counter.wait(); err != nil {
		return err
	}

	// 断点续传：用 mtime 判断远端已有内容是否属于本次上传的“未完成部分”。
	// 只有远端版本不早于本地文件时才续传；大小相同且 mtime 一致才视为已完成
	// 跳过，否则（目标端是旧文件、或 mtime 不一致无法确认内容相同）直接覆盖重传，
	// 避免在已变化的文件尾部拼接导致内容损坏。
	offset := int64(0)
	if ri, err := cl.Stat(remotePath); err == nil && !ri.IsDir() {
		remoteReady := !ri.ModTime().Before(localMtime)
		sameMtime := !ri.ModTime().IsZero() && !localMtime.IsZero() &&
			absDuration(ri.ModTime().Sub(localMtime)) <= 2*time.Second
		switch {
		case total > 0 && ri.Size() == total:
			if sameMtime {
				counter.add(int(total))
				if verifyTransferChecksum() {
					return verifySFTPFile(sess, localPath, remotePath)
				}
				return nil
			}
		case ri.Size() > 0 && ri.Size() < total && remoteReady:
			offset = ri.Size()
		}
	}

	var remote *sftplib.File
	if offset > 0 {
		remote, err = cl.OpenFile(remotePath, os.O_WRONLY|os.O_CREATE)
		if err != nil {
			return err
		}
		if _, err := remote.Seek(offset, io.SeekStart); err != nil {
			remote.Close()
			return err
		}
		if _, err := local.Seek(offset, io.SeekStart); err != nil {
			remote.Close()
			return err
		}
	} else {
		remote, err = cl.Create(remotePath)
		if err != nil {
			return err
		}
	}
	defer remote.Close()

	// 已存在的远端内容也计入进度，续传时进度不会卡在 0
	counter.add(int(offset))
	if _, err = io.Copy(remote, &progressReader{r: local, c: counter}); err != nil {
		return err
	}
	// 先把远端句柄关闭再校验，确保服务端已落盘
	if err := remote.Close(); err != nil {
		return err
	}
	// 把远端 mtime 对齐为本地 mtime：否则上传后远端时间是“现在”，
	// 镜像比较（按 mtime 绝对差判断）会一直把刚传的文件当成已变更。
	if !localMtime.IsZero() {
		_ = cl.Chtimes(remotePath, localMtime, localMtime)
	}
	if verifyTransferChecksum() {
		return verifySFTPFile(sess, localPath, remotePath)
	}
	return nil
}

// verifyTransferChecksum 是否开启传输完成后的 SHA-256 校验（默认关闭）。
func verifyTransferChecksum() bool {
	return settings.GetString(settings.KeyTransferVerifySHA256, "0") == "1"
}

// verifySFTPFile 比对本地文件与远端文件的 SHA-256，不一致时返回错误。
func verifySFTPFile(sess *sftpSession, localPath, remotePath string) error {
	localHash, err := fileutil.FileSHA256(localPath)
	if err != nil {
		return fmt.Errorf("计算本地文件 SHA-256 失败: %w", err)
	}
	remoteHash, err := remoteFileSHA256(sess, remotePath)
	if err != nil {
		return fmt.Errorf("计算远端文件 SHA-256 失败: %w", err)
	}
	if !strings.EqualFold(localHash, remoteHash) {
		return fmt.Errorf("SHA-256 校验失败：%s（本地 %s…，远端 %s…）",
			path.Base(remotePath), localHash[:12], remoteHash[:12])
	}
	return nil
}

// remoteFileSHA256 优先用服务端 sha256sum / shasum 计算（无需回传文件内容），
// 服务器没有这些命令时退回 SFTP 流式读取。
func remoteFileSHA256(sess *sftpSession, remotePath string) (string, error) {
	if sess.client != nil {
		for _, cmd := range []string{
			"sha256sum -- " + shQuote(remotePath),
			"shasum -a 256 " + shQuote(remotePath),
		} {
			out, err := runRemoteCommandOutput(sess.client, cmd)
			if err != nil {
				continue
			}
			fields := strings.Fields(out)
			if len(fields) > 0 && len(fields[0]) == 64 {
				return strings.ToLower(fields[0]), nil
			}
		}
	}
	f, err := sess.sftp.Open(remotePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return fileutil.ReaderSHA256(f)
}

// Download copies a remote file or directory (recursively) to the local path.
// Interrupted file transfers are resumed from the local file size.
// taskID 非空时可被 PauseTransfer / ResumeTransfer / CancelTransfer 控制。
func (s *SFTPFileService) Download(id, remotePath, localPath, taskID string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	transferctl.RefreshSpeedLimit()
	ctl := transferRegistry.Register(taskID)
	untrackCtl := sess.trackCtl(ctl)
	defer untrackCtl()
	fi, err := sess.sftp.Stat(remotePath)
	if err != nil {
		return err
	}
	if err := ctl.Wait(); err != nil {
		return err
	}
	if fi.IsDir() {
		// 一次遍历同时得到总大小和各级目录列表，下载时不再重复读目录
		plan := scanRemoteTree(sess.sftp, remotePath)
		counter := &transferCounter{
			id:    id,
			op:    "download",
			name:  path.Base(remotePath),
			total: plan.total,
			ctl:   ctl,
		}
		return s.downloadDir(sess, remotePath, localPath, counter, plan)
	}
	return s.downloadFile(sess, remotePath, localPath, nil, ctl)
}

// downloadDir downloads a directory tree with one shared progress counter.
// 文件下载由固定数量的 worker 并发执行。
func (s *SFTPFileService) downloadDir(sess *sftpSession, remoteDir, localDir string, counter *transferCounter, plan *remotePlan) error {
	cl := sess.sftp
	type fileJob struct{ remote, local string }
	jobs := make(chan fileJob, 32)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var errOnce sync.Once
	var firstErr error
	fail := func(err error) {
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	var wg sync.WaitGroup
	for i := 0; i < sftpDirWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if ctx.Err() != nil {
					continue
				}
				if err := s.downloadFile(sess, j.remote, j.local, counter, counter.ctl); err != nil {
					fail(err)
				}
			}
		}()
	}

	var walk func(remoteDir, localDir string) error
	walk = func(remoteDir, localDir string) error {
		entries, ok := plan.dirs[remoteDir]
		if !ok {
			var err error
			entries, err = cl.ReadDir(remoteDir)
			if err != nil {
				return err
			}
		}
		if err := os.MkdirAll(localDir, 0o755); err != nil {
			return err
		}
		for _, e := range entries {
			if err := counter.wait(); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			rp := path.Join(remoteDir, e.Name())
			lp := filepath.Join(localDir, e.Name())
			if e.IsDir() {
				if err := walk(rp, lp); err != nil {
					return err
				}
				continue
			}
			select {
			case jobs <- fileJob{remote: rp, local: lp}:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	if err := walk(remoteDir, localDir); err != nil {
		fail(err)
	}
	close(jobs)
	wg.Wait()
	return firstErr
}

// downloadFile downloads one file. A nil counter means a standalone transfer.
func (s *SFTPFileService) downloadFile(sess *sftpSession, remotePath, localPath string, counter *transferCounter, ctl *transferctl.Control) error {
	cl := sess.sftp
	id := sess.id
	remote, err := cl.Open(remotePath)
	if err != nil {
		return err
	}
	defer remote.Close()

	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return err
	}

	total := int64(0)
	var remoteMtime time.Time
	if st, err := remote.Stat(); err == nil {
		total = st.Size()
		remoteMtime = st.ModTime()
	}
	if counter == nil {
		counter = &transferCounter{id: id, op: "download", name: path.Base(remotePath), total: total, ctl: ctl}
	} else if counter.ctl == nil {
		counter.ctl = ctl
	}
	if err := counter.wait(); err != nil {
		return err
	}

	// 断点续传：本地已有内容必须不早于远端文件（即它是本次下载留下的
	// 未完成副本）才续传；大小相同且 mtime 一致才视为已完成跳过，否则覆盖重传。
	offset := int64(0)
	if li, err := os.Stat(localPath); err == nil && !li.IsDir() {
		localReady := !li.ModTime().Before(remoteMtime)
		sameMtime := !li.ModTime().IsZero() && !remoteMtime.IsZero() &&
			absDuration(li.ModTime().Sub(remoteMtime)) <= 2*time.Second
		switch {
		case total > 0 && li.Size() == total:
			if sameMtime {
				counter.add(int(total)) // 已完成：整个文件计入批次进度
				if verifyTransferChecksum() {
					return verifySFTPFile(sess, localPath, remotePath)
				}
				return nil
			}
		case li.Size() > 0 && li.Size() < total && localReady:
			offset = li.Size()
		}
	}

	flags := os.O_CREATE | os.O_WRONLY
	if offset == 0 {
		flags |= os.O_TRUNC
	}
	local, err := os.OpenFile(localPath, flags, 0o644)
	if err != nil {
		return err
	}
	defer local.Close()
	if offset > 0 {
		if _, err := remote.Seek(offset, io.SeekStart); err != nil {
			return err
		}
		if _, err := local.Seek(offset, io.SeekStart); err != nil {
			return err
		}
	}

	// 本地已有的内容也计入进度，续传时进度不会卡在 0
	counter.add(int(offset))
	if _, err = io.Copy(local, &progressReader{r: remote, c: counter}); err != nil {
		return err
	}
	// 把本地 mtime 对齐为远端 mtime，保证镜像比较结果稳定（否则本地时间是
	// 下载时刻“现在”，每次比较都会被判为与远端不同）。
	if err := local.Close(); err != nil {
		return err
	}
	if !remoteMtime.IsZero() {
		_ = os.Chtimes(localPath, remoteMtime, remoteMtime)
	}
	if verifyTransferChecksum() {
		return verifySFTPFile(sess, localPath, remotePath)
	}
	return nil
}

// isSparkTempName 判断文件名是否是 WriteFile 原子写使用的临时文件
// （形如 ".foo.txt.spark-tmp-1712345678901"）。
func isSparkTempName(name string) bool {
	return strings.HasPrefix(name, ".") && strings.Contains(name, ".spark-tmp-")
}

func (s *SFTPFileService) toFileEntry(cl *sftplib.Client, parent string, fi os.FileInfo) types.FileEntry {
	e := types.FileEntry{
		Name:    fi.Name(),
		Path:    path.Join(parent, fi.Name()),
		Size:    fi.Size(),
		Mode:    fi.Mode().String(),
		ModTime: fi.ModTime(),
		IsDir:   fi.IsDir(),
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		e.Symlink = true
		if target, err := cl.ReadLink(e.Path); err == nil {
			e.LinkTarget = target
		}
		if st, err := cl.Stat(e.Path); err == nil {
			e.IsDir = st.IsDir()
		}
	}
	return e
}

func (s *SFTPFileService) get(id string) (*sftpSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if sess, ok := s.sessions[id]; ok {
		return sess, nil
	}
	return nil, fmt.Errorf("SFTP 会话 %q 不存在", id)
}

func (s *SFTPFileService) ensure() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = make(map[string]*sftpSession)
	}
}

// absDuration 返回时间差的绝对值（避免为单处比较引入 math 依赖）。
func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

func ensureRemoteDir(cl *sftplib.Client, dir string) error {
	if dir == "" || dir == "." || dir == "/" {
		return nil
	}
	if _, err := cl.Stat(dir); err == nil {
		return nil
	}
	if err := ensureRemoteDir(cl, path.Dir(dir)); err != nil {
		return err
	}
	return cl.Mkdir(dir)
}

func removeRemote(cl *sftplib.Client, p string) error {
	// 用 Lstat：符号链接只删除链接本身，不跟随到目标目录
	fi, err := cl.Lstat(p)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return cl.Remove(p)
	}
	return removeRemoteDir(cl, p)
}

// removeRemoteDir 删除目录树：直接用 ReadDir 返回的类型，避免每个子项再
// Stat 一次；同一目录内的文件并发删除，大目录不必逐个等待往返。
func removeRemoteDir(cl *sftplib.Client, dir string) error {
	entries, err := cl.ReadDir(dir)
	if err != nil {
		return err
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	errCh := make(chan error, 1)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		wg.Add(1)
		go func(child string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if err := cl.Remove(child); err != nil {
				select {
				case errCh <- err:
				default:
				}
			}
		}(path.Join(dir, e.Name()))
	}
	wg.Wait()
	select {
	case err := <-errCh:
		return err
	default:
	}

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if err := removeRemoteDir(cl, path.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return cl.RemoveDirectory(dir)
}

// transferCounter accumulates bytes for one logical transfer (a single file or
// a whole directory tree) and throttles progress events.
type transferCounter struct {
	mu    sync.Mutex // 目录并发传输时保护 done/last
	id    string
	op    string
	name  string
	total int64
	done  int64
	last  time.Time
	// ctl 非空时用于暂停 / 取消检查（nil 表示普通内部传输，不可暂停）
	ctl *transferctl.Control
}

// wait 在任务暂停时阻塞，取消时返回 transferctl.ErrCanceled。
func (c *transferCounter) wait() error {
	if c.ctl == nil {
		return nil
	}
	return c.ctl.Wait()
}

func (c *transferCounter) add(n int) {
	if n <= 0 {
		return
	}
	c.mu.Lock()
	c.done += int64(n)
	now := time.Now()
	emit := now.Sub(c.last) >= 150*time.Millisecond || c.done >= c.total
	var ev types.TransferProgress
	if emit {
		c.last = now
		ev = types.TransferProgress{
			SessionID: c.id,
			Op:        c.op,
			Name:      c.name,
			Done:      c.done,
			Total:     c.total,
		}
	}
	c.mu.Unlock()
	if emit {
		if app := application.Get(); app != nil {
			app.Event.Emit("transfer:progress", ev)
		}
	}
}

// progressReader counts transferred bytes into a shared counter.
type progressReader struct {
	r io.Reader
	c *transferCounter
}

func (p *progressReader) Read(buf []byte) (int, error) {
	if err := p.c.wait(); err != nil {
		return 0, err
	}
	n, err := p.r.Read(buf)
	if n > 0 {
		if terr := transferctl.ThrottleBytesCtl(n, p.c.ctl); terr != nil {
			return 0, terr
		}
		p.c.add(n)
	}
	return n, err
}

// localPlan caches one traversal of a local directory tree: the grand total
// size plus per-directory entries, so the upload does not list dirs twice.
type localPlan struct {
	total int64
	dirs  map[string][]os.DirEntry
}

func scanLocalTree(root string) *localPlan {
	p := &localPlan{dirs: make(map[string][]os.DirEntry)}
	var walk func(dir string)
	walk = func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		p.dirs[dir] = entries
		for _, e := range entries {
			if e.IsDir() {
				walk(filepath.Join(dir, e.Name()))
			} else if info, ierr := e.Info(); ierr == nil {
				p.total += info.Size()
			}
		}
	}
	walk(root)
	return p
}

// remotePlan caches one traversal of a remote directory tree: the grand total
// size plus per-directory entries, so the download does not list dirs twice.
type remotePlan struct {
	total int64
	dirs  map[string][]os.FileInfo
}

func scanRemoteTree(cl *sftplib.Client, root string) *remotePlan {
	p := &remotePlan{dirs: make(map[string][]os.FileInfo)}
	var walk func(dir string)
	walk = func(dir string) {
		entries, err := cl.ReadDir(dir)
		if err != nil {
			return
		}
		p.dirs[dir] = entries
		for _, e := range entries {
			if e.IsDir() {
				walk(path.Join(dir, e.Name()))
			} else {
				p.total += e.Size()
			}
		}
	}
	walk(root)
	return p
}
