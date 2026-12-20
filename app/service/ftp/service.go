// Package ftp implements FTP(S) file operations exposed to the frontend
// as a Wails service. Upload/Download support directories (recursive) and
// best-effort resume via the REST command (falls back to full transfer when
// the server does not support it).
package ftp

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"spark/app/service/fileutil"
	"spark/app/service/settings"
	"spark/app/service/sshlib"
	"spark/app/service/transferctl"
	"spark/app/service/types"

	"github.com/jlaffaye/ftp"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// FTPFileService manages FTP sessions for remote file operations.
type FTPFileService struct {
	mu       sync.RWMutex
	sessions map[string]*ftpSession
	// searches 保存进行中的搜索，供 CancelSearch 置取消标记（key 为前端生成的 searchId）
	searches sync.Map
}

// ftpSearchState 是一次 FTP 搜索的取消标记，由前端 searchId 关联。
type ftpSearchState struct {
	cancel atomic.Bool
}

type ftpSession struct {
	id   string
	conn *ftp.ServerConn

	// 建连参数：上传/下载/复制会在独立连接上进行，避免长时间占用
	// 浏览用的控制连接锁（暂停或大文件传输时列表/统计仍可正常响应）。
	addr       string
	host       string
	username   string
	password   string
	useTLS     bool
	insecure   bool
	defaultDir string

	// mu 串行化对 FTP 控制连接的所有操作：jlaffaye/ftp 的 ServerConn 不是并发
	// 安全的，保活 NOOP 与列表/传输并发读写同一个 bufio 会崩溃（slice bounds
	// out of range panic）。
	mu     sync.Mutex
	stopKA chan struct{}
	kaOnce sync.Once
	kaWg   sync.WaitGroup

	// ctls 记录本会话上进行中的可暂停传输：断开会话时先取消它们，
	// 否则暂停中的传输会一直阻塞在传输协程里。
	ctlMu sync.Mutex
	ctls  map[*transferctl.Control]struct{}
}

// trackCtl 登记一个传输控制块，返回注销函数。
func (sess *ftpSession) trackCtl(c *transferctl.Control) func() {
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

// cancelCtls 取消本会话所有进行中的传输（让阻塞在 sess.mu 上的断开流程得以继续）。
func (sess *ftpSession) cancelCtls() {
	sess.ctlMu.Lock()
	for c := range sess.ctls {
		c.Cancel()
	}
	sess.ctlMu.Unlock()
}

// ServiceName implements application.ServiceName.
func (s *FTPFileService) ServiceName() string { return "FTPFileService" }

// transferRegistry 跟踪可暂停/取消的上传下载任务（按前端传入的 taskID）。
var transferRegistry = transferctl.NewRegistry()

// PauseTransfer 暂停指定任务的传输（在当前读写循环处阻塞等待继续）。
// 返回 false 表示后端没有找到对应的活动任务（可能已结束）。
func (s *FTPFileService) PauseTransfer(taskID string) bool { return transferRegistry.Pause(taskID) }

// ResumeTransfer 继续被暂停的传输任务。
func (s *FTPFileService) ResumeTransfer(taskID string) bool { return transferRegistry.Resume(taskID) }

// CancelTransfer 取消指定任务的传输。
func (s *FTPFileService) CancelTransfer(taskID string) bool { return transferRegistry.Cancel(taskID) }

// ReleaseTransfer 释放任务控制块。
func (s *FTPFileService) ReleaseTransfer(taskID string) { transferRegistry.Release(taskID) }

// Connect establishes an FTP (or explicit FTPS) session and logs in.
// It returns the new session id.
func (s *FTPFileService) Connect(opts types.ConnectOptions) (string, error) {
	if strings.TrimSpace(opts.Host) == "" {
		return "", errors.New("主机地址不能为空")
	}
	if opts.Port <= 0 || opts.Port > 65535 {
		opts.Port = 21
	}
	addr := net.JoinHostPort(opts.Host, strconv.Itoa(opts.Port))

	conn, err := dialFTP(addr, opts.Host, opts.Username, opts.Password, opts.TLS, opts.Insecure)
	if err != nil {
		return "", err
	}

	id := opts.SessionID
	if id == "" {
		id = types.NewID()
	}

	sess := &ftpSession{
		id: id, conn: conn, stopKA: make(chan struct{}),
		addr: addr, host: opts.Host, username: opts.Username, password: opts.Password,
		useTLS: opts.TLS, insecure: opts.Insecure, defaultDir: opts.DefaultDir,
	}

	s.ensure()
	s.mu.Lock()
	s.sessions[id] = sess
	s.mu.Unlock()

	// 保活：定期发送 NOOP，防止服务器空闲超时断开；连接死亡时通知前端并清理（间隔可在设置中调整）
	// 注意：控制连接忙（列表/传输进行中）时跳过本轮 NOOP，避免与传输并发读写同一连接
	if ka := settings.GetInt("keepalive.interval", 20); ka > 0 {
		sess.kaWg.Add(1)
		go func() {
			defer sess.kaWg.Done()
			sshlib.KeepAliveLoop(sess.stopKA, func() error {
				if !sess.mu.TryLock() {
					return nil // 连接正忙，本轮跳过；操作本身也在保活
				}
				defer sess.mu.Unlock()
				return conn.NoOp()
			}, time.Duration(ka)*time.Second, 10*time.Second, 3, func() {
				application.Get().Event.Emit("session:closed", types.SessionClosed{
					SessionID: id,
					Type:      "ftp",
					Reason:    "连接已断开",
				})
				// Disconnect 会等待 kaWg（含当前保活协程）退出，必须异步调用，
				// 否则保活协程等待自己退出导致死锁，控制连接永远不关闭。
				go func() { _ = s.Disconnect(id) }()
			})
		}()
	}

	if opts.DefaultDir != "" {
		_ = conn.ChangeDir(opts.DefaultDir) // best effort
	}
	return id, nil
}

// dialFTP 建立并登录一条 FTP 控制连接（可选显式 FTPS）。
func dialFTP(addr, host, user, pass string, useTLS, insecure bool) (*ftp.ServerConn, error) {
	var conn *ftp.ServerConn
	var err error
	if useTLS {
		tlsConf := &tls.Config{
			InsecureSkipVerify: insecure,
			ServerName:         host,
		}
		conn, err = ftp.Dial(addr,
			ftp.DialWithTimeout(15*time.Second),
			ftp.DialWithExplicitTLS(tlsConf),
		)
	} else {
		conn, err = ftp.Dial(addr, ftp.DialWithTimeout(15*time.Second))
	}
	if err != nil {
		return nil, fmt.Errorf("FTP 连接失败: %w", err)
	}
	if err := conn.Login(user, pass); err != nil {
		_ = conn.Quit()
		return nil, fmt.Errorf("FTP 登录失败: %w", err)
	}
	return conn, nil
}

// openTransferConn 为一次传输操作新建独立 FTP 连接并切到会话默认目录。
// 传输不持有 sess.mu，暂停/大文件读写不会阻塞目录浏览或断开会话。
func (sess *ftpSession) openTransferConn() (*ftp.ServerConn, error) {
	conn, err := dialFTP(sess.addr, sess.host, sess.username, sess.password, sess.useTLS, sess.insecure)
	if err != nil {
		return nil, err
	}
	if sess.defaultDir != "" {
		_ = conn.ChangeDir(sess.defaultDir) // best effort
	}
	return conn, nil
}

// Disconnect closes an FTP session.
func (s *FTPFileService) Disconnect(id string) error {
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
	// 取消进行中 / 暂停中的传输，避免它们占着 sess.mu 让 Quit 永远等下去
	sess.cancelCtls()
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.conn.Quit()
}

// Home returns the remote current directory.
func (s *FTPFileService) Home(id string) (string, error) {
	sess, err := s.get(id)
	if err != nil {
		return "", err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.conn.CurrentDir()
}

// List returns the entries of a remote directory.
func (s *FTPFileService) List(id, remotePath string) ([]types.FileEntry, error) {
	sess, err := s.get(id)
	if err != nil {
		return nil, err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if remotePath == "" {
		remotePath, err = sess.conn.CurrentDir()
		if err != nil {
			return nil, err
		}
	}
	entries, err := sess.conn.List(remotePath)
	if err != nil {
		return nil, err
	}
	out := make([]types.FileEntry, 0, len(entries))
	for _, e := range entries {
		// 部分 FTP 服务器的 LIST 会返回 . 和 ..（当前目录/上级目录），
		// 展示层过滤掉，避免出现在文件列表中。
		if e.Name == "." || e.Name == ".." {
			continue
		}
		out = append(out, types.FileEntry{
			Name:       e.Name,
			Path:       joinRemote(remotePath, e.Name),
			Size:       int64(e.Size),
			Mode:       entryTypeName(e.Type),
			ModTime:    e.Time,
			IsDir:      e.Type == ftp.EntryTypeFolder,
			Symlink:    e.Type == ftp.EntryTypeLink,
			LinkTarget: e.Target,
		})
	}
	// 目录在前、文件在后，同类按名称自然排序（与本地面板、编辑器目录树一致）
	fileutil.SortEntries(out)
	return out, nil
}

// Mkdir creates a remote directory (including missing parents).
func (s *FTPFileService) Mkdir(id, remotePath string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return ensureRemoteDir(sess.conn, remotePath)
}

// Rename renames or moves a remote path.
func (s *FTPFileService) Rename(id, oldPath, newPath string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.conn.Rename(oldPath, newPath)
}

// Remove deletes a remote file or directory (recursively for directories).
func (s *FTPFileService) Remove(id, remotePath string, isDir bool) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if isDir {
		return sess.conn.RemoveDirRecur(remotePath)
	}
	return sess.conn.Delete(remotePath)
}

// Search walks a remote directory recursively and returns filename matches
// (mode "name") or content matches (mode "content"). opts controls case
// sensitivity and regex (content only).
func (s *FTPFileService) Search(id, dir, pattern, mode string, opts types.SearchOptions) ([]types.SearchResult, error) {
	return s.search(id, dir, pattern, mode, "", opts)
}

// SearchStream 与 Search 相同，但可通过 CancelSearch(searchID) 取消。
// FTP 搜索不推送增量进度事件（结果在返回时一次性给出），仅用于支持取消。
func (s *FTPFileService) SearchStream(id, dir, pattern, mode, searchID string, opts types.SearchOptions) ([]types.SearchResult, error) {
	return s.search(id, dir, pattern, mode, searchID, opts)
}

// CancelSearch 请求取消指定 searchId 的搜索（尽力而为，已返回的结果仍有效）。
func (s *FTPFileService) CancelSearch(searchID string) {
	if searchID == "" {
		return
	}
	if v, ok := s.searches.Load(searchID); ok {
		if st, ok := v.(*ftpSearchState); ok {
			st.cancel.Store(true)
		}
	}
}

func (s *FTPFileService) search(id, dir, pattern, mode, searchID string, opts types.SearchOptions) ([]types.SearchResult, error) {
	sess, err := s.get(id)
	if err != nil {
		return nil, err
	}
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil, errors.New("请输入搜索关键字")
	}
	contentMode := strings.EqualFold(mode, "content")
	if contentMode {
		if err := fileutil.ValidateContentPattern(pattern, opts.CaseSensitive, opts.UseRegex); err != nil {
			return nil, err
		}
	}
	excludes := fileutil.CompileExcludes(opts.Exclude)
	st := &ftpSearchState{}
	if searchID != "" {
		s.searches.Store(searchID, st)
		defer s.searches.Delete(searchID)
	}

	// 搜索用独立连接，不持有浏览控制连接的锁：搜索期间目录浏览、重命名、
	// 断开会话都不受影响。
	conn, err := sess.openTransferConn()
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Quit() }()
	if dir == "" {
		if dir, err = conn.CurrentDir(); err != nil {
			return nil, err
		}
	}
	results := make([]types.SearchResult, 0, 64)
	w := conn.Walk(dir)
	for w.Next() {
		if st.cancel.Load() || len(results) >= fileutil.MaxSearchResults {
			break
		}
		if w.Err() != nil {
			continue
		}
		p := w.Path()
		if p == dir {
			continue // 跳过根目录本身
		}
		entry := w.Stat()
		name := path.Base(p)
		if fileutil.MatchesExclude(excludes, p, name) {
			if entry.Type == ftp.EntryTypeFolder {
				w.SkipDir()
			}
			continue
		}
		if entry.Type == ftp.EntryTypeFolder {
			if !contentMode && fileutil.MatchNameOpt(name, pattern, opts.CaseSensitive) {
				results = append(results, types.SearchResult{
					Path: p, Name: name, Size: int64(entry.Size), ModTime: entry.Time, IsDir: true,
				})
			}
			continue
		}
		if entry.Type != ftp.EntryTypeFile {
			continue // 跳过链接等非常规条目
		}
		if contentMode {
			if entry.Size == 0 || entry.Size > fileutil.MaxContentSearchSize {
				continue
			}
			rc, rerr := conn.Retr(p)
			if rerr != nil {
				continue
			}
			data, rerr := io.ReadAll(io.LimitReader(rc, fileutil.MaxContentSearchSize+1))
			_ = rc.Close()
			if rerr != nil || int64(len(data)) > fileutil.MaxContentSearchSize {
				continue
			}
			if fileutil.IsBinary(data) {
				continue
			}
			hits, herr := fileutil.MatchLinesOpt(data, pattern, fileutil.MaxMatchesPerFile, opts.CaseSensitive, opts.UseRegex)
			if herr != nil {
				return nil, herr
			}
			for _, h := range hits {
				results = append(results, types.SearchResult{
					Path: p, Name: name, Size: int64(entry.Size), ModTime: entry.Time,
					LineNo: h.LineNo, Line: h.Line,
				})
				if len(results) >= fileutil.MaxSearchResults {
					break
				}
			}
		} else if fileutil.MatchNameOpt(name, pattern, opts.CaseSensitive) {
			results = append(results, types.SearchResult{
				Path: p, Name: name, Size: int64(entry.Size), ModTime: entry.Time,
			})
		}
	}
	return results, nil
}

// DirSize returns the total size of a remote directory tree. FTP has no
// server-side size command, so the tree is listed recursively on an
// independent connection (browsing stays responsive while it runs).
func (s *FTPFileService) DirSize(id, remotePath string) (types.DirSizeInfo, error) {
	sess, err := s.get(id)
	if err != nil {
		return types.DirSizeInfo{}, err
	}
	conn, err := sess.openTransferConn()
	if err != nil {
		return types.DirSizeInfo{}, err
	}
	defer func() { _ = conn.Quit() }()
	if remotePath == "" {
		if remotePath, err = conn.CurrentDir(); err != nil {
			return types.DirSizeInfo{}, err
		}
	}
	info := types.DirSizeInfo{}
	var walk func(dir string)
	walk = func(dir string) {
		entries, lerr := conn.List(dir)
		if lerr != nil {
			return
		}
		for _, e := range entries {
			if e.Name == "." || e.Name == ".." {
				continue // 部分服务器的 LIST 会返回 . 和 ..，避免无限递归
			}
			switch e.Type {
			case ftp.EntryTypeFolder:
				walk(joinRemote(dir, e.Name))
			case ftp.EntryTypeFile:
				info.Files++
				if e.Size > 0 {
					info.Size += int64(e.Size)
				} else if sz, szErr := conn.FileSize(joinRemote(dir, e.Name)); szErr == nil && sz > 0 {
					info.Size += sz
				}
			}
		}
	}
	walk(remotePath)
	return info, nil
}

// Replace replaces every content match of pattern in files under dir,
// returning how many files and occurrences were changed.
func (s *FTPFileService) Replace(id, dir, pattern, replacement, mode string, opts types.SearchOptions) (types.ReplaceResult, error) {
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
	// 替换逐文件下载/回写，耗时可能很长：用独立连接执行，不占用浏览控制连接
	conn, err := sess.openTransferConn()
	if err != nil {
		return types.ReplaceResult{}, err
	}
	defer func() { _ = conn.Quit() }()
	if dir == "" {
		if dir, err = conn.CurrentDir(); err != nil {
			return types.ReplaceResult{}, err
		}
	}
	excludes := fileutil.CompileExcludes(opts.Exclude)
	res := types.ReplaceResult{}
	w := conn.Walk(dir)
	for w.Next() {
		if w.Err() != nil {
			continue
		}
		p := w.Path()
		if p == dir {
			continue
		}
		entry := w.Stat()
		name := path.Base(p)
		if fileutil.MatchesExclude(excludes, p, name) {
			if entry.Type == ftp.EntryTypeFolder {
				w.SkipDir()
			}
			continue
		}
		if entry.Type != ftp.EntryTypeFile {
			continue
		}
		if entry.Size == 0 || entry.Size > fileutil.MaxContentSearchSize {
			continue
		}
		rc, rerr := conn.Retr(p)
		if rerr != nil {
			continue
		}
		data, rerr := io.ReadAll(io.LimitReader(rc, fileutil.MaxContentSearchSize+1))
		_ = rc.Close()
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
		if werr := conn.Stor(p, strings.NewReader(string(out))); werr != nil {
			return types.ReplaceResult{}, ftpErrHint(werr)
		}
		res.Files++
		res.Occurrences += n
	}
	return res, nil
}

// ReadFile reads a remote text file for the built-in editor, enforcing a size
// limit and rejecting binary content.
func (s *FTPFileService) ReadFile(id, remotePath string) (string, error) {
	sess, err := s.get(id)
	if err != nil {
		return "", err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	rc, err := sess.conn.Retr(remotePath)
	if err != nil {
		return "", ftpErrHint(err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, fileutil.MaxEditSize+1))
	if err != nil {
		return "", ftpErrHint(err)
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
func (s *FTPFileService) ReadBinary(id, remotePath string) (string, error) {
	sess, err := s.get(id)
	if err != nil {
		return "", err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	rc, err := sess.conn.Retr(remotePath)
	if err != nil {
		return "", ftpErrHint(err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, fileutil.MaxPreviewSize+1))
	if err != nil {
		return "", ftpErrHint(err)
	}
	if int64(len(data)) > fileutil.MaxPreviewSize {
		return "", fmt.Errorf("文件过大（超过 %d MB），无法预览", fileutil.MaxPreviewSize>>20)
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// WriteFile overwrites a remote text file with the given content (FTP STOR).
func (s *FTPFileService) WriteFile(id, remotePath, content string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return ftpErrHint(sess.conn.Stor(remotePath, strings.NewReader(content)))
}

// Upload copies a local file or directory (recursively) to the remote path.
// Interrupted file transfers resume from the remote file size (REST).
func (s *FTPFileService) Upload(id, localPath, remotePath, taskID string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	transferctl.RefreshSpeedLimit()
	ctl := transferRegistry.Register(taskID)
	untrackCtl := sess.trackCtl(ctl)
	defer untrackCtl()
	if err := ctl.Wait(); err != nil {
		return err
	}
	// 传输使用独立连接，避免长时间持有 sess.mu 冻结整个 FTP 会话
	conn, err := sess.openTransferConn()
	if err != nil {
		return err
	}
	defer func() { _ = conn.Quit() }()
	fi, err := os.Stat(localPath)
	if err != nil {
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
		return ftpErrHint(s.uploadDir(conn, id, localPath, remotePath, counter, plan))
	}
	return ftpErrHint(s.uploadFile(conn, id, localPath, remotePath, nil, ctl))
}

// Copy copies a remote file or directory (recursively) to a new remote path.
func (s *FTPFileService) Copy(id, srcPath, dstPath string, isDir bool) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	transferctl.RefreshSpeedLimit()
	// 复制同样使用独立连接，不占用浏览用的控制连接锁。
	// 读、写各开一条连接：FTP 同一控制连接上不能同时挂着 RETR 的数据流又发
	// STOR，否则 STOR 会读到 RETR 残留的 226 响应而报错；用两条连接就能边读边写，
	// 不需要先落本地临时文件（避免大文件占用等量磁盘和双倍 IO）。
	dstConn, err := sess.openTransferConn()
	if err != nil {
		return err
	}
	defer func() { _ = dstConn.Quit() }()
	srcConn, err := sess.openTransferConn()
	if err != nil {
		return err
	}
	defer func() { _ = srcConn.Quit() }()
	total := int64(0)
	if isDir {
		total = scanRemoteTree(srcConn, srcPath).total
	} else if sz, szErr := srcConn.FileSize(srcPath); szErr == nil && sz > 0 {
		total = sz
	}
	counter := &transferCounter{id: id, op: "copy", name: path.Base(dstPath), total: total}
	return ftpErrHint(copyFTP(srcConn, dstConn, srcPath, dstPath, isDir, counter))
}

func copyFTP(srcConn, dstConn *ftp.ServerConn, src, dst string, isDir bool, counter *transferCounter) error {
	if !isDir {
		return copyFTPFile(srcConn, dstConn, src, dst, counter)
	}
	if err := ensureRemoteDir(dstConn, dst); err != nil {
		return err
	}
	entries, err := srcConn.List(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		sp := joinRemote(src, e.Name)
		dp := joinRemote(dst, e.Name)
		if e.Type == ftp.EntryTypeFolder {
			if err := copyFTP(srcConn, dstConn, sp, dp, true, counter); err != nil {
				return err
			}
			continue
		}
		if err := copyFTPFile(srcConn, dstConn, sp, dp, counter); err != nil {
			return err
		}
	}
	return nil
}

// copyFTPFile 用两条独立连接边 RETR 边 STOR 流式复制单个文件，
// 进度按读取的字节数上报。
func copyFTPFile(srcConn, dstConn *ftp.ServerConn, src, dst string, counter *transferCounter) error {
	rc, err := srcConn.Retr(src)
	if err != nil {
		return err
	}
	storErr := dstConn.Stor(dst, &progressReader{r: rc, c: counter})
	closeErr := rc.Close()
	if storErr != nil {
		return storErr
	}
	return closeErr
}

// uploadDir uploads a directory tree. All files in the tree share one counter
// and its grand total, so progress moves 0→100% across the whole directory
// instead of resetting for every file.
func (s *FTPFileService) uploadDir(conn *ftp.ServerConn, id, localDir, remoteDir string, counter *transferCounter, plan *localPlan) error {
	entries, ok := plan.dirs[localDir]
	if !ok {
		var err error
		entries, err = os.ReadDir(localDir)
		if err != nil {
			return err
		}
	}
	if err := ensureRemoteDir(conn, remoteDir); err != nil {
		return err
	}
	for _, e := range entries {
		if err := counter.wait(); err != nil {
			return err
		}
		lp := filepath.Join(localDir, e.Name())
		rp := joinRemote(remoteDir, e.Name())
		if e.IsDir() {
			if err := s.uploadDir(conn, id, lp, rp, counter, plan); err != nil {
				return err
			}
		} else {
			if err := s.uploadFile(conn, id, lp, rp, counter, counter.ctl); err != nil {
				return err
			}
		}
	}
	return nil
}

// uploadFile uploads one file. A nil counter means a standalone transfer
// (progress is reported per file); directory transfers pass a shared counter.
func (s *FTPFileService) uploadFile(conn *ftp.ServerConn, id, localPath, remotePath string, counter *transferCounter, ctl *transferctl.Control) error {
	local, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer local.Close()

	// uploadDir 已确保目录存在，只有单文件上传才需要在这里补建父目录
	if counter == nil {
		if err := ensureRemoteDir(conn, path.Dir(remotePath)); err != nil {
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

	// 断点续传：只有远端已有内容不早于本地文件（属于本次上传的未完成
	// 部分）才续传或跳过；否则直接覆盖重传，避免旧文件尾部拼接导致损坏。
	// 服务器不支持 MDTM 获取时间时保守地整文件重传。
	offset := int64(0)
	if sz, err := conn.FileSize(remotePath); err == nil && sz > 0 && sz <= total {
		remoteReady := false
		if mt, terr := conn.GetTime(remotePath); terr == nil {
			remoteReady = !mt.Before(localMtime)
		}
		switch {
		case total > 0 && sz == total:
			if remoteReady {
				counter.add(int(total))
				return s.verifyTransferred(conn, remotePath, localPath)
			}
		case sz < total && remoteReady:
			offset = sz
		}
	}

	pr := &progressReader{r: local, c: counter}

	if offset > 0 {
		// 已存在的远端内容也计入进度，续传时进度不会卡在 0
		counter.add(int(offset))
		// REST 只告诉服务器从 offset 开始写入，本地文件也必须跳到同一位置，
		// 否则会把文件头重复写进远端，续传后内容错乱。
		if _, serr := local.Seek(offset, io.SeekStart); serr != nil {
			counter.done -= offset
			if err := conn.Stor(remotePath, pr); err != nil {
				return err
			}
			return s.verifyTransferred(conn, remotePath, localPath)
		}
		// StorFrom 需要服务器支持 REST STREAM，失败则退回整文件上传
		if err := conn.StorFrom(remotePath, pr, uint64(offset)); err != nil {
			if _, serr := local.Seek(0, io.SeekStart); serr != nil {
				return err
			}
			counter.done -= offset
			if err := conn.Stor(remotePath, pr); err != nil {
				return err
			}
			return s.verifyTransferred(conn, remotePath, localPath)
		}
		return s.verifyTransferred(conn, remotePath, localPath)
	}
	if err := conn.Stor(remotePath, pr); err != nil {
		return err
	}
	return s.verifyTransferred(conn, remotePath, localPath)
}

// Download copies a remote file or directory (recursively) to the local path.
// isDir tells the service the remote path is a directory (FTP LIST cannot be
// reliably used to stat a single path). Interrupted file transfers resume
// from the local file size (REST).
func (s *FTPFileService) Download(id, remotePath, localPath string, isDir bool, taskID string) error {
	sess, err := s.get(id)
	if err != nil {
		return err
	}
	transferctl.RefreshSpeedLimit()
	ctl := transferRegistry.Register(taskID)
	untrackCtl := sess.trackCtl(ctl)
	defer untrackCtl()
	if err := ctl.Wait(); err != nil {
		return err
	}
	// 传输使用独立连接，避免长时间持有 sess.mu 冻结整个 FTP 会话
	conn, err := sess.openTransferConn()
	if err != nil {
		return err
	}
	defer func() { _ = conn.Quit() }()
	if isDir {
		// 一次遍历同时得到总大小和各级目录列表，下载时不再重复列目录
		plan := scanRemoteTree(conn, remotePath)
		counter := &transferCounter{
			id:    id,
			op:    "download",
			name:  path.Base(remotePath),
			total: plan.total,
			ctl:   ctl,
		}
		return ftpErrHint(s.downloadDir(conn, id, remotePath, localPath, counter, plan))
	}
	return ftpErrHint(s.downloadFile(conn, id, remotePath, localPath, nil, ctl))
}

func (s *FTPFileService) downloadDir(conn *ftp.ServerConn, id, remoteDir, localDir string, counter *transferCounter, plan *remotePlan) error {
	entries, ok := plan.dirs[remoteDir]
	if !ok {
		var err error
		entries, err = conn.List(remoteDir)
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
		rp := joinRemote(remoteDir, e.Name)
		lp := filepath.Join(localDir, e.Name)
		if e.Type == ftp.EntryTypeFolder {
			if err := s.downloadDir(conn, id, rp, lp, counter, plan); err != nil {
				return err
			}
		} else if e.Type == ftp.EntryTypeFile {
			if err := s.downloadFile(conn, id, rp, lp, counter, counter.ctl); err != nil {
				return err
			}
		}
	}
	return nil
}

// downloadFile downloads one file. A nil counter means a standalone transfer;
// directory transfers pass a shared counter with the tree's grand total.
func (s *FTPFileService) downloadFile(conn *ftp.ServerConn, id, remotePath, localPath string, counter *transferCounter, ctl *transferctl.Control) error {
	if err := os.MkdirAll(filepath.Dir(localPath), 0o755); err != nil {
		return err
	}

	total := int64(0)
	if sz, err := conn.FileSize(remotePath); err == nil && sz >= 0 {
		total = sz
	}
	if counter == nil {
		counter = &transferCounter{id: id, op: "download", name: path.Base(remotePath), total: total, ctl: ctl}
	} else if counter.ctl == nil {
		counter.ctl = ctl
	}
	if err := counter.wait(); err != nil {
		return err
	}

	// 断点续传：本地已有内容必须不早于远端文件（是本次下载留下的未完成
	// 副本）才续传或跳过；本地副本更旧说明远端已更新，覆盖重传。
	// 服务器不支持 MDTM 获取时间时保守地整文件重下。
	offset := int64(0)
	if li, err := os.Stat(localPath); err == nil && !li.IsDir() && total > 0 && li.Size() <= total {
		localReady := false
		if mt, terr := conn.GetTime(remotePath); terr == nil {
			localReady = !li.ModTime().Before(mt)
		}
		switch {
		case li.Size() == total:
			if localReady {
				counter.add(int(total)) // 已完成，计入总进度
				return s.verifyTransferred(conn, remotePath, localPath)
			}
		case li.Size() > 0 && localReady:
			offset = li.Size()
		}
	}

	var rc io.ReadCloser
	var err error
	if offset > 0 {
		rc, err = conn.RetrFrom(remotePath, uint64(offset))
		if err != nil {
			// 服务器不支持 REST：退回整文件下载
			offset = 0
			rc, err = conn.Retr(remotePath)
		}
	} else {
		rc, err = conn.Retr(remotePath)
	}
	if err != nil {
		return err
	}
	defer rc.Close()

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
		if _, err := local.Seek(offset, io.SeekStart); err != nil {
			return err
		}
		counter.add(int(offset))
	}

	if _, err = io.Copy(local, &progressReader{r: rc, c: counter}); err != nil {
		return err
	}
	// 先结束数据连接并关闭本地句柄，再在同一控制连接上做校验读取
	_ = rc.Close()
	if err := local.Close(); err != nil {
		return err
	}
	return s.verifyTransferred(conn, remotePath, localPath)
}

// verifyTransferChecksum 是否开启传输完成后的 SHA-256 校验（默认关闭）。
func verifyTransferChecksum() bool {
	return settings.GetString(settings.KeyTransferVerifySHA256, "0") == "1"
}

// verifyTransferred 在开启校验时比对本地与远端文件的 SHA-256。
func (s *FTPFileService) verifyTransferred(conn *ftp.ServerConn, remotePath, localPath string) error {
	if !verifyTransferChecksum() {
		return nil
	}
	localHash, err := fileutil.FileSHA256(localPath)
	if err != nil {
		return fmt.Errorf("计算本地文件 SHA-256 失败: %w", err)
	}
	rc, err := conn.Retr(remotePath)
	if err != nil {
		return fmt.Errorf("读取远端文件校验失败: %w", ftpErrHint(err))
	}
	remoteHash, rerr := fileutil.ReaderSHA256(rc)
	_ = rc.Close()
	if rerr != nil {
		return fmt.Errorf("计算远端文件 SHA-256 失败: %w", rerr)
	}
	if !strings.EqualFold(localHash, remoteHash) {
		return fmt.Errorf("SHA-256 校验失败：%s（本地 %s…，远端 %s…）",
			path.Base(remotePath), localHash[:12], remoteHash[:12])
	}
	return nil
}

func joinRemote(dir, name string) string {
	if dir == "" || dir == "/" {
		return "/" + name
	}
	return dir + "/" + name
}

// ftpErrHint 在数据连接相关错误上补充被动端口提示（常见原因：服务器防火墙/
// 安全组未放行 FTP 被动端口范围，或服务器被动端口配置错误）。
func ftpErrHint(err error) error {
	if err == nil {
		return nil
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "dial tcp") || strings.Contains(msg, "refused") ||
		strings.Contains(msg, "no route") || strings.Contains(msg, "timed out") {
		return fmt.Errorf("%w（无法连接 FTP 数据端口——通常是服务器防火墙/安全组未放行被动端口范围，或服务器被动模式配置错误，请在服务器 FTP 设置中检查被动端口并放行）", err)
	}
	return err
}

func entryTypeName(t ftp.EntryType) string {
	switch t {
	case ftp.EntryTypeFolder:
		return "dir"
	case ftp.EntryTypeLink:
		return "link"
	default:
		return "file"
	}
}

func (s *FTPFileService) get(id string) (*ftpSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if sess, ok := s.sessions[id]; ok {
		return sess, nil
	}
	return nil, fmt.Errorf("FTP 会话 %q 不存在", id)
}

func (s *FTPFileService) ensure() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = make(map[string]*ftpSession)
	}
}

func ensureRemoteDir(conn *ftp.ServerConn, dir string) error {
	if dir == "" || dir == "." || dir == "/" {
		return nil
	}
	if remoteEntryExists(conn, dir) {
		return nil
	}
	if err := ensureRemoteDir(conn, path.Dir(dir)); err != nil {
		return err
	}
	if err := conn.MakeDir(dir); err != nil {
		// 并发创建或上级确保后已存在：再确认一次，存在即视为成功
		if remoteEntryExists(conn, dir) {
			return nil
		}
		return err
	}
	return nil
}

// remoteEntryExists reports whether the remote path exists. MLST (GetEntry) is a
// single-round-trip check; LIST is the fallback when the server lacks MLST.
func remoteEntryExists(conn *ftp.ServerConn, dir string) bool {
	if e, err := conn.GetEntry(dir); err == nil && e != nil {
		return true
	}
	if _, err := conn.List(dir); err == nil {
		return true
	}
	return false
}

// transferCounter accumulates bytes for one logical transfer (a single file or
// a whole directory tree) and throttles progress events.
type transferCounter struct {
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
	c.done += int64(n)
	now := time.Now()
	if now.Sub(c.last) >= 150*time.Millisecond || c.done >= c.total {
		c.last = now
		application.Get().Event.Emit("transfer:progress", types.TransferProgress{
			SessionID: c.id,
			Op:        c.op,
			Name:      c.name,
			Done:      c.done,
			Total:     c.total,
		})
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
	dirs  map[string][]*ftp.Entry
}

func scanRemoteTree(conn *ftp.ServerConn, root string) *remotePlan {
	p := &remotePlan{dirs: make(map[string][]*ftp.Entry)}
	var walk func(dir string)
	walk = func(dir string) {
		entries, err := conn.List(dir)
		if err != nil {
			return
		}
		p.dirs[dir] = entries
		for _, e := range entries {
			switch e.Type {
			case ftp.EntryTypeFolder:
				walk(joinRemote(dir, e.Name))
			case ftp.EntryTypeFile:
				if e.Size > 0 {
					p.total += int64(e.Size)
				} else if sz, szErr := conn.FileSize(joinRemote(dir, e.Name)); szErr == nil && sz > 0 {
					p.total += sz
				}
			}
		}
	}
	walk(root)
	return p
}
