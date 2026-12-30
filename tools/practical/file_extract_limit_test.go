package practical

import (
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"testing"

	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
	"github.com/stretchr/testify/require"
)

func decompress(t *testing.T, cfg *FileToolConfig, src, dst string) error {
	t.Helper()
	_, err := NewFileCompressionTool(cfg).Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{
		"operation": "decompress", "path": src, "destination": dst,
	}})
	return err
}

func writeGzip(t *testing.T, path string, body []byte) {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	_, err := gw.Write(body)
	require.NoError(t, err)
	require.NoError(t, gw.Close())
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
}

// 解压按实际写出的字节计额度：单个 gzip 与 zip 全部条目之和都不能超过 MaxFileSize，恰好等于上限可以通过。
func TestDecompressSizeLimit(t *testing.T) {
	const limit = 10
	tests := []struct {
		name    string
		archive func(t *testing.T, path string)
		ext     string
		wantErr bool
	}{
		{"gzip 恰好等于上限", func(t *testing.T, p string) { writeGzip(t, p, bytes.Repeat([]byte("a"), limit)) }, ".gz", false},
		{"gzip 超过上限", func(t *testing.T, p string) { writeGzip(t, p, bytes.Repeat([]byte("a"), limit+1)) }, ".gz", true},
		{"gzip 高压缩比炸弹", func(t *testing.T, p string) { writeGzip(t, p, make([]byte, 1<<20)) }, ".gz", true},
		{"zip 条目合计恰好等于上限", func(t *testing.T, p string) {
			writeZip(t, p, map[string]string{"a": "aaaaa", "b": "bbbbb"})
		}, ".zip", false},
		{"zip 单条未超但合计超过上限", func(t *testing.T, p string) {
			writeZip(t, p, map[string]string{"a": "aaaaa", "b": "bbbbbb"})
		}, ".zip", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "in"+tt.ext)
			tt.archive(t, src)
			err := decompress(t, &FileToolConfig{BasePath: dir, MaxFileSize: limit}, src, filepath.Join(dir, "out"))
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			require.Equal(t, agentErrors.KindInvalidInput, agentErrors.KindOf(err), err)
			leftovers, err := filepath.Glob(filepath.Join(dir, "out", ".tmp-*"))
			require.NoError(t, err)
			require.Empty(t, leftovers)
		})
	}
}

// 条目数超限在写任何东西之前就拒绝，连解压目录都不建。
func TestDecompressEntryLimit(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "in.zip")
	writeZip(t, src, map[string]string{"a": "1", "b": "2", "c": "3"})
	dst := filepath.Join(dir, "out")

	err := decompress(t, &FileToolConfig{BasePath: dir, MaxExtractEntries: 2}, src, dst)
	require.Equal(t, agentErrors.KindInvalidInput, agentErrors.KindOf(err), err)
	require.NoDirExists(t, dst)

	require.NoError(t, decompress(t, &FileToolConfig{BasePath: dir, MaxExtractEntries: 3}, src, dst))
}

// 不大于 0 的上限按默认值处理，零值配置不会让工具拒绝一切。
func TestFileToolConfigLimitDefaults(t *testing.T) {
	tests := []struct {
		name        string
		cfg         FileToolConfig
		wantSize    int64
		wantEntries int
	}{
		{"零值", FileToolConfig{}, defaultMaxFileSize, defaultMaxExtractEntries},
		{"负数", FileToolConfig{MaxFileSize: -1, MaxExtractEntries: -1}, defaultMaxFileSize, defaultMaxExtractEntries},
		{"显式值", FileToolConfig{MaxFileSize: 5, MaxExtractEntries: 7}, 5, 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.wantSize, tt.cfg.maxFileSize())
			require.Equal(t, tt.wantEntries, tt.cfg.maxExtractEntries())
		})
	}

	dir := t.TempDir()
	src := filepath.Join(dir, "in.zip")
	writeZip(t, src, map[string]string{"a": "1"})
	require.NoError(t, decompress(t, &FileToolConfig{BasePath: dir}, src, filepath.Join(dir, "out")))
}

// 归档可以只有文件条目而没有父目录条目，解压时补建父目录。
func TestDecompressZipWithoutDirEntries(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "in.zip")
	writeZip(t, src, map[string]string{"x/y/z.txt": "deep", "top.txt": "top"})
	dst := filepath.Join(dir, "out")
	require.NoError(t, decompress(t, &FileToolConfig{BasePath: dir}, src, dst))
	got, err := os.ReadFile(filepath.Join(dst, "x", "y", "z.txt"))
	require.NoError(t, err)
	require.Equal(t, "deep", string(got))
}

// 新建目录数与条目数共用一个上限：一个条目名就能建出很多层目录，不计数就绕过了条目限制。
func TestDecompressDirectoryLimit(t *testing.T) {
	tests := []struct {
		name    string
		entries map[string]string
		wantErr bool
	}{
		{"补建父目录恰好等于上限", map[string]string{"a/b/c/f.txt": "x"}, false},
		{"补建父目录超过上限", map[string]string{"a/b/c/d/f.txt": "x"}, true},
		{"显式目录条目超过上限", map[string]string{"a/b/c/d/": ""}, true},
		{"已有目录不重复计数", map[string]string{"a/b/f.txt": "x", "a/b/g.txt": "y", "a/c/h.txt": "z"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "in.zip")
			writeZip(t, src, tt.entries)
			err := decompress(t, &FileToolConfig{BasePath: dir, MaxExtractEntries: 3}, src, filepath.Join(dir, "out"))
			if !tt.wantErr {
				require.NoError(t, err)
				return
			}
			require.Equal(t, agentErrors.KindInvalidInput, agentErrors.KindOf(err), err)
		})
	}
}

// 源文件没有扩展名时默认输出名就是源文件本身，必须拒绝而不是覆盖归档。
func TestDecompressRefusesOverwritingSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "archive")
	writeGzip(t, src, []byte("payload"))
	before, err := os.ReadFile(src)
	require.NoError(t, err)
	_, err = NewFileCompressionTool(&FileToolConfig{BasePath: dir}).Execute(context.Background(), &interfaces.ToolInput{Args: map[string]interface{}{
		"operation": "decompress", "path": src, "options": map[string]interface{}{"compression": "gzip"},
	}})
	require.Equal(t, agentErrors.KindInvalidInput, agentErrors.KindOf(err), err)
	after, err := os.ReadFile(src)
	require.NoError(t, err)
	require.Equal(t, before, after)
}
