package sftp

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"spark/app/service/types"

	sftplib "github.com/pkg/sftp"
)

// mirrorMaxFiles 限制一次比较的文件数量，防止误选大目录导致遍历过久。
const mirrorMaxFiles = 200000

type mirrorFile struct {
	size  int64
	mtime time.Time
}

// CompareMirror 比较本地目录与远程目录树，返回差异清单（dry-run，不做任何修改）。
// direction 为 "upload"（本地 → 远程）或 "download"（远程 → 本地）；
// deleteExtra 为 true 时，把目标端多余的文件也列为删除项（仅文件，不动目录）。
func (s *SFTPFileService) CompareMirror(id, localDir, remoteDir, direction string, deleteExtra bool) (types.MirrorDiff, error) {
	sess, err := s.get(id)
	if err != nil {
		return types.MirrorDiff{}, err
	}
	if direction != "upload" && direction != "download" {
		return types.MirrorDiff{}, errors.New("同步方向无效")
	}
	if strings.TrimSpace(localDir) == "" || strings.TrimSpace(remoteDir) == "" {
		return types.MirrorDiff{}, errors.New("本地目录和远程目录都不能为空")
	}
	if fi, err := os.Stat(localDir); err != nil {
		return types.MirrorDiff{}, errors.New("本地目录不可用：" + err.Error())
	} else if !fi.IsDir() {
		return types.MirrorDiff{}, errors.New("本地路径不是目录")
	}
	if st, serr := sess.sftp.Stat(remoteDir); serr == nil && !st.IsDir() {
		return types.MirrorDiff{}, errors.New("远程路径不是目录")
	}

	locals := make(map[string]mirrorFile)
	remotes := make(map[string]mirrorFile)
	// 遍历过程中计数并提前中止，避免超大目录先占满内存才报错
	count := 0
	var localSkipped, remoteSkipped []string
	if err := walkLocalFiles(localDir, "", locals, &count, &localSkipped); err != nil {
		return types.MirrorDiff{}, err
	}
	if err := walkRemoteFiles(sess.sftp, remoteDir, "", remotes, &count, &remoteSkipped); err != nil {
		return types.MirrorDiff{}, err
	}
	return buildMirrorDiff(direction, deleteExtra, locals, remotes, localSkipped, remoteSkipped), nil
}

// buildMirrorDiff 根据两侧遍历结果计算差异清单。localSkipped / remoteSkipped 是遍历时
// 因不可读而跳过的子目录前缀；删除多余文件时会跳过这些子树，避免把“未读到”误判为“多余”。
func buildMirrorDiff(direction string, deleteExtra bool, locals, remotes map[string]mirrorFile,
	localSkipped, remoteSkipped []string) types.MirrorDiff {
	var items []types.MirrorItem
	add := func(rel, action, reason string, size int64) {
		items = append(items, types.MirrorItem{Rel: rel, Action: action, Reason: reason, Size: size})
	}
	// mtime 差异按绝对值比较：源比目标旧时同样算变更，否则单向比较会漏掉
	// “目标端文件比源端更新”的情况。
	mtimeDiff := func(a, b time.Time) time.Duration {
		d := a.Sub(b)
		if d < 0 {
			d = -d
		}
		return d
	}
	if direction == "upload" {
		for rel, l := range locals {
			r, ok := remotes[rel]
			switch {
			case !ok:
				add(rel, "upload", "new", l.size)
			case l.size != r.size || mtimeDiff(l.mtime, r.mtime) > 2*time.Second:
				add(rel, "upload", "changed", l.size)
			}
		}
		if deleteExtra {
			for rel := range remotes {
				if _, ok := locals[rel]; ok {
					continue
				}
				// 本地对应目录不可读时，remotes 中的文件可能只是本地没遍历到，不能删除
				if underSkippedDir(rel, localSkipped) {
					continue
				}
				add(rel, "delete-remote", "extra", 0)
			}
		}
	} else {
		for rel, r := range remotes {
			l, ok := locals[rel]
			switch {
			case !ok:
				add(rel, "download", "new", r.size)
			case r.size != l.size || mtimeDiff(r.mtime, l.mtime) > 2*time.Second:
				add(rel, "download", "changed", r.size)
			}
		}
		if deleteExtra {
			for rel := range locals {
				if _, ok := remotes[rel]; ok {
					continue
				}
				// 远程对应目录不可读时，locals 中的文件可能只是远程没遍历到，不能删除
				if underSkippedDir(rel, remoteSkipped) {
					continue
				}
				add(rel, "delete-local", "extra", 0)
			}
		}
	}

	sort.Slice(items, func(i, j int) bool { return items[i].Rel < items[j].Rel })
	diff := types.MirrorDiff{Items: items}
	for _, it := range items {
		if it.Action == "upload" || it.Action == "download" {
			diff.Bytes += it.Size
		}
	}

	// 汇总遍历警告（排序保证输出稳定）
	var warnings []string
	ls := append([]string(nil), localSkipped...)
	rs := append([]string(nil), remoteSkipped...)
	sort.Strings(ls)
	sort.Strings(rs)
	for _, dir := range ls {
		warnings = append(warnings, "本地子目录无法读取，已跳过："+dir)
	}
	for _, dir := range rs {
		warnings = append(warnings, "远程子目录无法读取，已跳过："+dir)
	}
	diff.Warnings = warnings
	return diff
}

// underSkippedDir 判断 rel 是否位于遍历时被跳过的目录之下（含该目录本身）。
func underSkippedDir(rel string, skipped []string) bool {
	for _, dir := range skipped {
		if rel == dir || strings.HasPrefix(rel, dir+"/") {
			return true
		}
	}
	return false
}

// errMirrorTooManyFiles 在遍历超过文件数量上限时返回。
var errMirrorTooManyFiles = errors.New("目录文件数量过多（超过 20 万），请缩小同步范围")

func walkLocalFiles(root, prefix string, out map[string]mirrorFile, count *int, unreadable *[]string) error {
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(prefix)))
	if err != nil {
		if prefix == "" {
			return err
		}
		*unreadable = append(*unreadable, prefix)
		return nil // 子目录不可读时跳过，不中断整体比较
	}
	for _, e := range entries {
		rel := path.Join(prefix, e.Name())
		if e.IsDir() {
			if err := walkLocalFiles(root, rel, out, count, unreadable); err != nil {
				return err
			}
			continue
		}
		info, ierr := e.Info()
		if ierr != nil {
			continue
		}
		*count++
		if *count > mirrorMaxFiles {
			return errMirrorTooManyFiles
		}
		out[rel] = mirrorFile{size: info.Size(), mtime: info.ModTime()}
	}
	return nil
}

func walkRemoteFiles(cl *sftplib.Client, root, prefix string, out map[string]mirrorFile, count *int, unreadable *[]string) error {
	entries, err := cl.ReadDir(path.Join(root, prefix))
	if err != nil {
		if prefix == "" {
			return err
		}
		*unreadable = append(*unreadable, prefix)
		return nil // 子目录不可读时跳过，不中断整体比较
	}
	for _, e := range entries {
		rel := path.Join(prefix, e.Name())
		if e.IsDir() {
			if err := walkRemoteFiles(cl, root, rel, out, count, unreadable); err != nil {
				return err
			}
			continue
		}
		*count++
		if *count > mirrorMaxFiles {
			return errMirrorTooManyFiles
		}
		out[rel] = mirrorFile{size: e.Size(), mtime: e.ModTime()}
	}
	return nil
}
