// Package fileutil provides small helpers shared by the local / SFTP / FTP
// services for file search and the built-in text editor (binary detection,
// name/content matching, replacement and size limits).
package fileutil

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"

	"spark/app/service/types"
)

// ReaderSHA256 计算 r 全部内容的 SHA-256（小写十六进制）。
func ReaderSHA256(r io.Reader) (string, error) {
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FileSHA256 计算本地文件的 SHA-256（小写十六进制）。
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return ReaderSHA256(f)
}

const (
	// MaxContentSearchSize is the largest file (bytes) inspected during
	// content search; bigger files are skipped.
	MaxContentSearchSize = 10 << 20
	// MaxEditSize is the largest file (bytes) the built-in editor opens.
	MaxEditSize = 20 << 20
	// MaxPreviewSize is the largest file (bytes) loaded for image/PDF preview.
	MaxPreviewSize = 32 << 20
	// MaxMatchesPerFile caps how many content matches are returned per file.
	MaxMatchesPerFile = 200
	// MaxSearchResults caps the total number of results returned per search.
	MaxSearchResults = 5000
)

// LineHit is one matched line from a content search.
type LineHit struct {
	LineNo int
	Line   string
}

// SortEntries 按「目录在前、文件在后，同类按名称不区分大小写自然排序」整理列表，
// 让本地 / SFTP / FTP 与编辑器目录树保持一致的展示顺序。
func SortEntries(entries []types.FileEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		return compareNaturalName(a.Name, b.Name) < 0
	})
}

// compareNaturalName 大小写不敏感的自然排序：file2 排在 file10 前面。
func compareNaturalName(a, b string) int {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	i, j := 0, 0
	for i < len(la) && j < len(lb) {
		ca, cb := la[i], lb[j]
		if isASCIIDigit(ca) && isASCIIDigit(cb) {
			si, sj := i, j
			for i < len(la) && isASCIIDigit(la[i]) {
				i++
			}
			for j < len(lb) && isASCIIDigit(lb[j]) {
				j++
			}
			na := strings.TrimLeft(la[si:i], "0")
			nb := strings.TrimLeft(lb[sj:j], "0")
			if len(na) != len(nb) {
				if len(na) < len(nb) {
					return -1
				}
				return 1
			}
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			continue
		}
		if ca != cb {
			if ca < cb {
				return -1
			}
			return 1
		}
		i++
		j++
	}
	if i < len(la) {
		return 1
	}
	if j < len(lb) {
		return -1
	}
	return 0
}

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

// IsBinary reports whether data looks binary by sampling for NUL bytes.
func IsBinary(data []byte) bool {
	n := len(data)
	if n > 8192 {
		n = 8192
	}
	for _, b := range data[:n] {
		if b == 0 {
			return true
		}
	}
	return false
}

// MatchName reports whether a file name matches pattern (case-insensitive
// substring match). Kept for the documents service which has no case option.
func MatchName(name, pattern string) bool {
	return MatchNameOpt(name, pattern, false)
}

// MatchNameOpt is MatchName with explicit case sensitivity.
func MatchNameOpt(name, pattern string, caseSensitive bool) bool {
	if caseSensitive {
		return strings.Contains(name, pattern)
	}
	return strings.Contains(strings.ToLower(name), strings.ToLower(pattern))
}

// MatchLines searches data line by line for pattern (case-insensitive),
// returning up to max hits. Long lines are truncated for display.
// Kept for the documents service; use MatchLinesOpt for case/regex control.
func MatchLines(data []byte, pattern string, max int) []LineHit {
	hits, _ := MatchLinesOpt(data, pattern, max, false, false)
	return hits
}

// MatchLinesOpt searches data line by line for pattern, honouring case
// sensitivity and (for content search) regex mode. It returns an error when
// the regex pattern is invalid.
func MatchLinesOpt(data []byte, pattern string, max int, caseSensitive, useRegex bool) ([]LineHit, error) {
	if max <= 0 {
		max = MaxMatchesPerFile
	}
	re, err := compileContentMatcher(pattern, caseSensitive, useRegex)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(data), "\n")
	hits := make([]LineHit, 0, 8)
	for i, line := range lines {
		if re.MatchString(line) {
			line = strings.TrimRight(line, "\r")
			if len(line) > 500 {
				line = line[:500] + "…"
			}
			hits = append(hits, LineHit{LineNo: i + 1, Line: line})
			if len(hits) >= max {
				break
			}
		}
	}
	return hits, nil
}

// ReplaceAllContent replaces every content match of pattern in data with
// replacement, returning the new content and the number of replaced matches.
// replacement follows Go regexp expansion rules ($1 etc.), matching VS Code.
func ReplaceAllContent(data []byte, pattern, replacement string, caseSensitive, useRegex bool) ([]byte, int, error) {
	re, err := compileContentMatcher(pattern, caseSensitive, useRegex)
	if err != nil {
		return nil, 0, err
	}
	count := len(re.FindAllIndex(data, -1))
	out := re.ReplaceAll(data, []byte(replacement))
	return out, count, nil
}

// splitExcludePatterns splits an exclude string on commas and newlines and
// trims each resulting pattern.
func splitExcludePatterns(exclude string) []string {
	fields := strings.FieldsFunc(exclude, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(fields))
	for _, s := range fields {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// DefaultExcludeDirs 是搜索/替换默认跳过的目录名。用户填写的排除在此之上叠加，
// 避免默认把 node_modules、.git、构建产物等整棵树扫一遍。
var DefaultExcludeDirs = []string{
	".git", ".svn", ".hg", "node_modules", "bower_components",
	"dist", "build", "out", "target", "vendor",
	".venv", "venv", "__pycache__", ".idea", ".vscode",
}

// DefaultExcludeFiles 是默认跳过的文件通配（压缩产物、锁文件、日志等）。
var DefaultExcludeFiles = []string{"*.min.js", "*.min.css", "*.map", "*.lock", "package-lock.json", "*.log"}

// binaryExts 是内容搜索时无需打开就能判定为二进制的扩展名。
var binaryExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".ico": true,
	".bmp": true, ".tif": true, ".tiff": true, ".psd": true, ".pdf": true,
	".zip": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true, ".7z": true,
	".rar": true, ".tar": true, ".jar": true, ".war": true, ".class": true,
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".bin": true, ".iso": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
	".mp3": true, ".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".webm": true,
	".flac": true, ".wav": true, ".db": true, ".sqlite": true, ".sqlite3": true,
}

// IsLikelyBinaryName reports whether name looks binary by extension.
func IsLikelyBinaryName(name string) bool {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return false
	}
	return binaryExts[strings.ToLower(name[i:])]
}

// ExcludePatterns splits an exclude string into individual patterns.
func ExcludePatterns(exclude string) []string {
	return splitExcludePatterns(exclude)
}

// CompileExcludes compiles comma/newline-separated glob patterns into regexps.
// 用户排除始终叠加内置默认排除；重复模式只编译一次，非法模式静默跳过。
func CompileExcludes(exclude string) []*regexp.Regexp {
	patterns := splitExcludePatterns(exclude)
	seen := make(map[string]bool, len(patterns)+len(DefaultExcludeDirs)+len(DefaultExcludeFiles))
	merged := make([]string, 0, len(patterns)+len(DefaultExcludeDirs)+len(DefaultExcludeFiles))
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		merged = append(merged, p)
	}
	for _, p := range patterns {
		add(p)
	}
	for _, p := range DefaultExcludeDirs {
		add(p)
	}
	for _, p := range DefaultExcludeFiles {
		add(p)
	}
	res := make([]*regexp.Regexp, 0, len(merged))
	for _, p := range merged {
		if re, err := regexp.Compile(globToRegexp(p)); err == nil {
			res = append(res, re)
		}
	}
	return res
}

// MatchesExclude reports whether fullPath (normalized to forward slashes) or
// its base name matches any compiled exclude glob.
func MatchesExclude(res []*regexp.Regexp, fullPath, baseName string) bool {
	if len(res) == 0 {
		return false
	}
	norm := strings.ReplaceAll(fullPath, "\\", "/")
	for _, re := range res {
		if re.MatchString(norm) || re.MatchString(baseName) {
			return true
		}
	}
	return false
}

// globToRegexp converts a shell-style glob supporting ** / * / ? into a
// regular expression string (path separator is '/').
func globToRegexp(pattern string) string {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				if i+2 < len(pattern) && pattern[i+2] == '/' {
					b.WriteString("(.*/)?")
					i += 2
				} else {
					b.WriteString(".*")
					i++
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(pattern[i])))
		}
	}
	b.WriteString("$")
	return b.String()
}

// ValidateContentPattern returns an error if pattern is not a valid regular
// expression in regex mode. Literal mode never fails.
func ValidateContentPattern(pattern string, caseSensitive, useRegex bool) error {
	_, err := compileContentMatcher(pattern, caseSensitive, useRegex)
	return err
}

// compileContentMatcher builds a regexp for content matching. When useRegex is
// false the pattern is treated as a literal substring (quoted); case
// insensitivity is applied via the (?i) flag.
func compileContentMatcher(pattern string, caseSensitive, useRegex bool) (*regexp.Regexp, error) {
	expr := pattern
	if !useRegex {
		expr = regexp.QuoteMeta(pattern)
	}
	if !caseSensitive {
		expr = "(?i)" + expr
	}
	return regexp.Compile(expr)
}
