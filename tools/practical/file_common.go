package practical

import (
	"bufio"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	shared "github.com/kart-io/goagent/constants"
	agentErrors "github.com/kart-io/goagent/errors"
)

// FileToolConfig 文件工具通用配置
type FileToolConfig struct {
	BasePath string
	// MaxFileSize 限制单个读取文件的大小，也限制一次解压实际写出的总字节数；不大于 0 时按默认值。
	MaxFileSize int64
	// MaxExtractEntries 限制一次 zip 解压的条目数（不大于 0 时按默认值）。
	MaxExtractEntries int
	AllowedPaths      []string
	ForbiddenPaths    []string
}

const (
	defaultMaxFileSize       = 100 * 1024 * 1024
	defaultMaxExtractEntries = 10000
)

func (c *FileToolConfig) maxFileSize() int64 {
	if c.MaxFileSize <= 0 {
		return defaultMaxFileSize
	}
	return c.MaxFileSize
}

func (c *FileToolConfig) maxExtractEntries() int {
	if c.MaxExtractEntries <= 0 {
		return defaultMaxExtractEntries
	}
	return c.MaxExtractEntries
}

// DefaultFileToolConfig 返回默认配置
func DefaultFileToolConfig() *FileToolConfig {
	return &FileToolConfig{
		MaxFileSize:       defaultMaxFileSize,
		MaxExtractEntries: defaultMaxExtractEntries,
		ForbiddenPaths: []string{
			"/etc",
			"/sys",
			"/proc",
		},
	}
}

// fileParams 定义文件操作参数
type fileParams struct {
	Operation   string      `json:"operation"`
	Path        string      `json:"path"`
	Content     string      `json:"content"`
	Destination string      `json:"destination"`
	Pattern     string      `json:"pattern"`
	Options     fileOptions `json:"options"`
}

// fileOptions 定义文件操作选项
type fileOptions struct {
	Encoding    string `json:"encoding"`
	Recursive   bool   `json:"recursive"`
	Format      string `json:"format"`
	Compression string `json:"compression"`
	Lines       int    `json:"lines"`
	Offset      int64  `json:"offset"`
	Follow      bool   `json:"follow"`
	Permissions string `json:"permissions"`
}

// resolveToolPath 把调用方传入的路径定为绝对路径并校验，工具随后只用返回值。
// 相对路径以 BasePath 为基准；未设 BasePath 时才按进程工作目录。
func resolveToolPath(config *FileToolConfig, path string) (string, error) {
	if path == "" {
		return "", agentErrors.New(agentErrors.KindInvalidInput, "path is required")
	}
	// 拼接会词法消去 ".."，须在拼接前检查。
	if err := rejectDotDot(path); err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) && config.BasePath != "" {
		path = filepath.Join(config.BasePath, path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", agentErrors.Wrapf(err, agentErrors.KindInvalidInput, "invalid path %q", path)
	}
	if err := validatePath(config, abs); err != nil {
		return "", err
	}
	return abs, nil
}

// rejectDotDot 拒绝含 ".." 分段的路径：校验先词法清理再解析链接，内核却先跟随链接再取父目录，link/.. 两边落点不同。
func rejectDotDot(path string) error {
	for _, seg := range strings.Split(filepath.ToSlash(path), "/") {
		if seg == ".." {
			return agentErrors.Newf(agentErrors.KindPermissionDenied, "path %q must not contain '..'", path)
		}
	}
	return nil
}

// validatePath 验证路径安全性
func validatePath(config *FileToolConfig, path string) error {
	if err := rejectDotDot(path); err != nil {
		return err
	}

	// 按符号链接解析后的真实位置判断，否则根目录内的链接可把访问带到根目录外。
	realPath, err := resolvePath(path)
	if err != nil {
		return agentErrors.Wrapf(err, resolveErrorKind(err), "cannot resolve path %q", path)
	}

	// 硬链接的其他名字可能在根目录外，经此名读写即读写那份文件；无法枚举其他名字，只能整体拒绝。
	if info, err := os.Lstat(realPath); err == nil && info.Mode().IsRegular() {
		if n := linkCount(info); n > 1 {
			return agentErrors.Newf(agentErrors.KindPermissionDenied, "path %q is a hard link with %d names", path, n)
		}
	}

	if err := checkRoots(config, path, realPath); err != nil {
		return err
	}
	// 叶子是链接时，删除、改名、覆盖动的是链接所在目录，那个目录的真实位置也须在根目录内。
	// 叶子就是根本身（如 BasePath 是链接）时其所在目录必然在根外，不在此列。
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 && !isRoot(config, realPath) {
		realDir, err := resolvePath(filepath.Dir(path))
		if err != nil {
			return agentErrors.Wrapf(err, resolveErrorKind(err), "cannot resolve path %q", path)
		}
		if err := checkRoots(config, path, realDir); err != nil {
			return err
		}
	}

	return nil
}

// isRoot 判断已解析的 realPath 是否恰为 BasePath 或某个 AllowedPaths 根。
func isRoot(config *FileToolConfig, realPath string) bool {
	for _, root := range append([]string{config.BasePath}, config.AllowedPaths...) {
		if root == "" {
			continue
		}
		if r, err := resolvePath(root); err == nil && r == realPath {
			return true
		}
	}
	return false
}

// checkRoots 按 ForbiddenPaths、BasePath、AllowedPaths 判断已解析的 realPath，报错时用调用方给的 path。
func checkRoots(config *FileToolConfig, path, realPath string) error {
	for _, forbidden := range config.ForbiddenPaths {
		in, err := within(realPath, forbidden)
		if err != nil {
			return err
		}
		if in {
			return agentErrors.Newf(agentErrors.KindPermissionDenied, "access to path %q is forbidden", path)
		}
	}

	if config.BasePath != "" {
		in, err := within(realPath, config.BasePath)
		if err != nil {
			return err
		}
		if !in {
			return agentErrors.Newf(agentErrors.KindPermissionDenied, "path %q must be within base path", path)
		}
	}

	if len(config.AllowedPaths) > 0 {
		allowed := false
		for _, root := range config.AllowedPaths {
			in, err := within(realPath, root)
			if err != nil {
				return err
			}
			if in {
				allowed = true
				break
			}
		}
		if !allowed {
			return agentErrors.Newf(agentErrors.KindPermissionDenied, "path %q is not within any allowed path", path)
		}
	}

	return nil
}

// within 按目录分段判断 absPath 是否位于 root 之内（含 root 本身），避免字符串前缀把 /a/subx 当成 /a/sub 的子路径。
// root 同样解析符号链接，absPath 须已由 resolvePath 解析。
func within(absPath, root string) (bool, error) {
	absRoot, err := resolvePath(root)
	if err != nil {
		return false, agentErrors.Wrapf(err, resolveErrorKind(err), "cannot resolve path %q", root)
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil {
		return false, nil
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)), nil
}

// resolvePath 返回解析符号链接后的绝对路径。路径尚不存在时（如待写入的文件）解析最近的已存在祖先再拼回剩余部分；
// 悬空或成环的链接无法确定落点，直接拒绝。解析与随后的文件操作之间仍有竞态，宿主须保证根目录不被不可信方改写。
func resolvePath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	rest := ""
	for cur := abs; ; {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return filepath.Join(resolved, rest), nil
		}
		if _, lerr := os.Lstat(cur); lerr == nil || !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// resolveErrorKind 区分解析失败的原因：中间段是文件属参数错误；其余（含悬空、成环链接）落点不明，按无权访问处理。
// filepath.EvalSymlinks 对成环链接返回不带 ELOOP 的字符串错误，无法可靠识别。
func resolveErrorKind(err error) agentErrors.Kind {
	if errors.Is(err, syscall.ENOTDIR) {
		return agentErrors.KindInvalidInput
	}
	return agentErrors.KindPermissionDenied
}

// readLines 从文件中读取指定行数
func readLines(file *os.File, lines int) (string, error) {
	scanner := bufio.NewScanner(file)
	var result []string
	count := 0

	for scanner.Scan() && count < lines {
		result = append(result, scanner.Text())
		count++
	}

	return strings.Join(result, "\n"), scanner.Err()
}

// calculateMD5 计算 MD5 校验和
func calculateMD5(data []byte) string {
	hash := md5.Sum(data)
	return hex.EncodeToString(hash[:])
}

// calculateSHA256 计算 SHA256 校验和
func calculateSHA256(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

// calculateChecksum 计算校验和（默认使用 MD5）
func calculateChecksum(data []byte) string {
	return calculateMD5(data)
}

// detectMimeType 检测文件的 MIME 类型
func detectMimeType(data []byte) string {
	if len(data) == 0 {
		return shared.ContentTypeOctetStream
	}

	// 使用标准库检测 MIME 类型（检测前 512 字节）
	mimeType := http.DetectContentType(data)

	// 标准库返回格式如 "text/plain; charset=utf-8"，需要取主类型
	if idx := strings.Index(mimeType, ";"); idx != -1 {
		mimeType = strings.TrimSpace(mimeType[:idx])
	}

	return mimeType
}

// isBinary 判断文件是否为二进制文件
func isBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}

	// 使用 MIME 类型判断
	mimeType := detectMimeType(data)

	// 文本类型
	if strings.HasPrefix(mimeType, "text/") {
		return false
	}

	// JSON/XML 等结构化文本
	textTypes := []string{
		"application/json",
		"application/xml",
		"application/javascript",
		"application/x-sh",
	}
	for _, textType := range textTypes {
		if mimeType == textType {
			return false
		}
	}

	// 默认视为二进制
	return true
}

// writeFileAtomic 先写同目录临时文件再改名到 dst：中途失败（如子项越界被拒）既不留半成品，也不破坏已有的 dst。
// 已有 dst 时须可写并沿用其权限，否则按 perm 新建并受 umask 约束，与直接创建 dst 一致。
// write 须自行关闭其上层写入器（gzip/zip 关闭时才写出尾部），返回的大小因此是完整文件的大小。
func writeFileAtomic(dst string, perm fs.FileMode, write func(*os.File) error) (os.FileInfo, error) {
	old, err := existingRegular(dst)
	if err != nil {
		return nil, err
	}
	name, err := tempPath(dst)
	if err != nil {
		return nil, err
	}
	tmp, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return nil, err
	}
	// 以改名成功为准而非 retErr：write 回调 panic 时同样清理临时文件。
	renamed := false
	defer func() {
		if !renamed {
			_ = tmp.Close()
			_ = os.Remove(name)
		}
	}()
	if old != nil {
		if err := tmp.Chmod(old.Mode().Perm()); err != nil {
			return nil, err
		}
	}
	if err := write(tmp); err != nil {
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(name, dst); err != nil {
		return nil, err
	}
	renamed = true
	return os.Stat(dst)
}

// existingRegular 返回 dst 处已有的普通文件。改名不看目标自身的写权限，按直接写入的规则探测，只读文件仍不可覆盖。
func existingRegular(dst string) (fs.FileInfo, error) {
	old, err := os.Lstat(dst)
	if err != nil || !old.Mode().IsRegular() {
		return nil, nil
	}
	probe, err := os.OpenFile(dst, os.O_WRONLY, 0)
	if err != nil {
		return nil, err
	}
	_ = probe.Close()
	return old, nil
}

// tempPath 返回 dst 同目录下的随机临时名。不带原名，原名接近文件名长度上限时也不会超长。
func tempPath(dst string) (string, error) {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(dst), ".tmp-"+hex.EncodeToString(suffix[:])), nil
}
