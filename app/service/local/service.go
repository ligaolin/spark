// Package local exposes local filesystem operations and native dialogs
// to the frontend (used by the file-manager local pane).
package local

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"spark/app/service/fileutil"
	"spark/app/service/types"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// localSearchEvent 与 SFTP 搜索共用同一事件名，前端 SearchPanel 统一处理。
const localSearchEvent = "sftp:search"

// LocalService provides local directory listing, dialogs and simple file ops.
type LocalService struct {
	searchMu sync.Mutex
	searches map[string]*atomic.Bool
}

// CancelSearch 请求取消指定 searchId 的本地搜索（尽力而为，已返回的结果仍有效）。
func (l *LocalService) CancelSearch(searchID string) {
	if searchID == "" {
		return
	}
	l.searchMu.Lock()
	flag := l.searches[searchID]
	l.searchMu.Unlock()
	if flag != nil {
		flag.Store(true)
	}
}

func (l *LocalService) registerSearch(searchID string) *atomic.Bool {
	flag := &atomic.Bool{}
	if searchID == "" {
		return flag
	}
	l.searchMu.Lock()
	if l.searches == nil {
		l.searches = make(map[string]*atomic.Bool)
	}
	l.searches[searchID] = flag
	l.searchMu.Unlock()
	return flag
}

func (l *LocalService) unregisterSearch(searchID string) {
	if searchID == "" {
		return
	}
	l.searchMu.Lock()
	delete(l.searches, searchID)
	l.searchMu.Unlock()
}

// ServiceName implements application.ServiceName.
func (l *LocalService) ServiceName() string { return "LocalService" }

// Home returns the current user's home directory.
func (l *LocalService) Home() (string, error) {
	return os.UserHomeDir()
}

// List returns the entries of a local directory (directories first, then by name).
func (l *LocalService) List(dir string) ([]types.FileEntry, error) {
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	dir = filepath.Clean(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make([]types.FileEntry, 0, len(entries))
	for _, de := range entries {
		fi, err := de.Info()
		if err != nil {
			continue
		}
		e := types.FileEntry{
			Name:    de.Name(),
			Path:    filepath.Join(dir, de.Name()),
			Size:    fi.Size(),
			Mode:    fi.Mode().String(),
			ModTime: fi.ModTime(),
			IsDir:   de.IsDir(),
		}
		if de.Type()&os.ModeSymlink != 0 {
			e.Symlink = true
			if target, err := os.Readlink(e.Path); err == nil {
				e.LinkTarget = target
			}
			if st, err := os.Stat(e.Path); err == nil {
				e.IsDir = st.IsDir()
			}
		}
		out = append(out, e)
	}
	fileutil.SortEntries(out)
	return out, nil
}

// DirSize walks dir recursively and returns the total size of its regular
// files. Unreadable entries are skipped so a permission error deep in the tree
// does not abort the whole calculation.
func (l *LocalService) DirSize(dir string) (types.DirSizeInfo, error) {
	root := expandUserPath(dir)
	info := types.DirSizeInfo{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if p == root {
				return walkErr
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		fi, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		info.Files++
		if fi.Mode().IsRegular() {
			info.Size += fi.Size()
		}
		return nil
	})
	return info, err
}

// PickFiles opens a native multi-select file dialog. An empty title falls
// back to the upload dialog title.
func (l *LocalService) PickFiles(title string) ([]string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "选择要上传的文件"
	}
	return application.Get().Dialog.OpenFile().
		SetTitle(title).
		CanChooseFiles(true).
		CanChooseDirectories(false).
		PromptForMultipleSelection()
}

// PickOpenFile opens a native single-file dialog for reading a local file.
func (l *LocalService) PickOpenFile(title string) (string, error) {
	if strings.TrimSpace(title) == "" {
		title = "选择文件"
	}
	return application.Get().Dialog.OpenFile().
		SetTitle(title).
		CanChooseFiles(true).
		CanChooseDirectories(false).
		PromptForSingleSelection()
}

// ReadTextFile reads a local text file (supports leading ~ for home dir),
// with the same size / binary guards as ReadFile so a huge or binary file
// cannot be pulled into memory and shipped across the bridge.
func (l *LocalService) ReadTextFile(path string) (string, error) {
	path = expandUserPath(path)
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", errors.New("不能读取目录")
	}
	if st.Size() > fileutil.MaxEditSize {
		return "", fmt.Errorf("文件过大（超过 %d MB），无法读取", fileutil.MaxEditSize>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if fileutil.IsBinary(data) {
		return "", errors.New("该文件为二进制文件，无法按文本读取")
	}
	return string(data), nil
}

func expandUserPath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		return filepath.Join(home, p[2:])
	}
	return p
}

// PickDirectory opens a native directory chooser.
func (l *LocalService) PickDirectory() (string, error) {
	return application.Get().Dialog.OpenFile().
		SetTitle("选择目录").
		CanChooseFiles(false).
		CanChooseDirectories(true).
		PromptForSingleSelection()
}

// DefaultDownloadDir returns the user's Downloads folder (falls back to the
// home directory). Used as the save location when the user cancels the
// directory picker during a download.
func (l *LocalService) DefaultDownloadDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "Downloads")
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		return dir, nil
	}
	return home, nil
}

// PickSaveFile opens a native save dialog with a suggested filename.
func (l *LocalService) PickSaveFile(defaultName string) (string, error) {
	return application.Get().Dialog.SaveFile().
		SetFilename(defaultName).
		PromptForSingleSelection()
}

// Mkdir creates a local directory (including missing parents).
func (l *LocalService) Mkdir(dir string) error {
	return os.MkdirAll(dir, 0o755)
}

// Rename renames or moves a local path.
func (l *LocalService) Rename(oldPath, newPath string) error {
	return os.Rename(oldPath, newPath)
}

// Remove deletes a local file or directory (recursively).
func (l *LocalService) Remove(p string) error {
	return os.RemoveAll(p)
}

// Copy copies a local file or directory (recursively) to a new path.
// The destination parent directory is created when missing.
func (l *LocalService) Copy(src, dst string) error {
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	absDst, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	// 目标是源自身或其子目录时，递归复制会无限套娃（或把源文件截断），直接拒绝
	if rel, rerr := filepath.Rel(absSrc, absDst); rerr == nil {
		sep := string(filepath.Separator)
		if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+sep)) {
			return errors.New("不能复制到自身或自身的子目录中")
		}
	}
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return copyLocalFile(src, dst, fi.Mode().Perm())
	}
	if err := os.MkdirAll(dst, fi.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := l.Copy(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyLocalFile(src, dst string, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Search walks a local directory recursively and returns filename matches
// (mode "name") or content matches (mode "content"). opts controls case
// sensitivity and regex (content only).
func (l *LocalService) Search(dir, pattern, mode string, opts types.SearchOptions) ([]types.SearchResult, error) {
	return l.search(dir, pattern, mode, opts, "")
}

// SearchStream 与 Search 相同，但会通过 sftp:search 事件推送进度与增量结果，
// 并可被 CancelSearch(searchID) 取消（与 SFTP 搜索保持同一套前端协议）。
func (l *LocalService) SearchStream(dir, pattern, mode, searchID string, opts types.SearchOptions) ([]types.SearchResult, error) {
	return l.search(dir, pattern, mode, opts, searchID)
}

func (l *LocalService) search(dir, pattern, mode string, opts types.SearchOptions, searchID string) ([]types.SearchResult, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return nil, errors.New("请输入搜索关键字")
	}
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	dir = filepath.Clean(dir)
	contentMode := strings.EqualFold(mode, "content")
	if contentMode {
		if err := fileutil.ValidateContentPattern(pattern, opts.CaseSensitive, opts.UseRegex); err != nil {
			return nil, err
		}
	}
	excludes := fileutil.CompileExcludes(opts.Exclude)
	results := make([]types.SearchResult, 0, 64)

	// 流式进度：按批推送增量结果，节流避免事件风暴
	enabled := searchID != ""
	flag := l.registerSearch(searchID)
	defer l.unregisterSearch(searchID)
	var dirs, files int
	var batch []types.SearchResult
	last := time.Now()
	emit := func(done, cancelled bool) {
		if !enabled {
			return
		}
		ev := batch
		batch = nil
		application.Get().Event.Emit(localSearchEvent, types.SearchProgress{
			SearchID:  searchID,
			Dirs:      dirs,
			Files:     files,
			Matches:   len(results),
			Results:   ev,
			Done:      done,
			Cancelled: cancelled,
		})
		last = time.Now()
	}
	addResult := func(r types.SearchResult) {
		results = append(results, r)
		if !enabled {
			return
		}
		batch = append(batch, r)
		if len(batch) >= 40 || time.Since(last) >= 120*time.Millisecond {
			emit(false, false)
		}
	}

	cancelled := false
	err := filepath.Walk(dir, func(p string, info os.FileInfo, werr error) error {
		if flag.Load() {
			cancelled = true
			return filepath.SkipAll
		}
		if werr != nil {
			return nil // 跳过不可读的目录/文件
		}
		if p == dir {
			return nil // 跳过根目录本身
		}
		name := filepath.Base(p)
		if fileutil.MatchesExclude(excludes, p, name) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if len(results) >= fileutil.MaxSearchResults {
			return filepath.SkipAll
		}
		if info.IsDir() {
			dirs++
			if !contentMode && fileutil.MatchNameOpt(name, pattern, opts.CaseSensitive) {
				addResult(types.SearchResult{
					Path: p, Name: name, Size: info.Size(), ModTime: info.ModTime(), IsDir: true,
				})
			}
			return nil
		}
		files++
		if contentMode {
			if info.Size() <= 0 || info.Size() > fileutil.MaxContentSearchSize {
				return nil
			}
			data, rerr := os.ReadFile(p)
			if rerr != nil {
				return nil
			}
			if fileutil.IsBinary(data) {
				return nil
			}
			hits, herr := fileutil.MatchLinesOpt(data, pattern, fileutil.MaxMatchesPerFile, opts.CaseSensitive, opts.UseRegex)
			if herr != nil {
				return herr
			}
			for _, h := range hits {
				addResult(types.SearchResult{
					Path: p, Name: name, Size: info.Size(), ModTime: info.ModTime(),
					LineNo: h.LineNo, Line: h.Line,
				})
				if len(results) >= fileutil.MaxSearchResults {
					return filepath.SkipAll
				}
			}
			return nil
		}
		if fileutil.MatchNameOpt(name, pattern, opts.CaseSensitive) {
			addResult(types.SearchResult{
				Path: p, Name: name, Size: info.Size(), ModTime: info.ModTime(),
			})
		}
		return nil
	})
	if enabled {
		emit(true, cancelled)
	}
	return results, err
}

// Replace replaces every content match of pattern in files under dir,
// returning how many files and occurrences were changed.
func (l *LocalService) Replace(dir, pattern, replacement, mode string, opts types.SearchOptions) (types.ReplaceResult, error) {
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
		dir, _ = os.UserHomeDir()
	}
	dir = filepath.Clean(dir)
	excludes := fileutil.CompileExcludes(opts.Exclude)
	res := types.ReplaceResult{}
	err := filepath.Walk(dir, func(p string, info os.FileInfo, werr error) error {
		if werr != nil {
			return nil
		}
		if p == dir {
			return nil
		}
		name := filepath.Base(p)
		if fileutil.MatchesExclude(excludes, p, name) {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if info.IsDir() || info.Size() <= 0 || info.Size() > fileutil.MaxContentSearchSize {
			return nil
		}
		data, rerr := os.ReadFile(p)
		if rerr != nil {
			return nil
		}
		if fileutil.IsBinary(data) {
			return nil
		}
		out, n, cerr := fileutil.ReplaceAllContent(data, pattern, replacement, opts.CaseSensitive, opts.UseRegex)
		if cerr != nil {
			return cerr
		}
		if n == 0 {
			return nil
		}
		if werr := os.WriteFile(p, out, info.Mode().Perm()); werr != nil {
			return werr
		}
		res.Files++
		res.Occurrences += n
		return nil
	})
	return res, err
}

// ReadFile reads a local text file for the built-in editor, enforcing a size
// limit and rejecting binary content.
func (l *LocalService) ReadFile(path string) (string, error) {
	path = expandUserPath(path)
	// 先 Stat 再读：直接 os.ReadFile 会把超大文件整段读进内存导致 OOM
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", errors.New("不能读取目录")
	}
	if st.Size() > fileutil.MaxEditSize {
		return "", fmt.Errorf("文件过大（超过 %d MB），无法在编辑器中打开", fileutil.MaxEditSize>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if fileutil.IsBinary(data) {
		return "", errors.New("该文件为二进制文件，无法用文本编辑器打开")
	}
	return string(data), nil
}

// WriteFile writes text content to a local file atomically (temp file in the
// same directory + rename), preserving existing permissions and following
// symlinks so the link itself is not replaced by a regular file.
func (l *LocalService) WriteFile(path, content string) error {
	path = expandUserPath(path)
	realPath := path
	if target, err := filepath.EvalSymlinks(path); err == nil {
		realPath = target
	}
	perm := os.FileMode(0o644)
	if st, err := os.Stat(realPath); err == nil {
		perm = st.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(realPath), "."+filepath.Base(realPath)+".spark-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.WriteString(content); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	if err := os.Rename(tmpName, realPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ReadBinary reads a local file and returns its content as base64 (used by
// the image/PDF preview), capped at fileutil.MaxPreviewSize.
func (l *LocalService) ReadBinary(path string) (string, error) {
	path = expandUserPath(path)
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", errors.New("不能预览目录")
	}
	if st.Size() > fileutil.MaxPreviewSize {
		return "", fmt.Errorf("文件过大（超过 %d MB），无法预览", fileutil.MaxPreviewSize>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(data), nil
}
