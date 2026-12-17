package practical

import (
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kart-io/goagent/codec/json"
	agentcore "github.com/kart-io/goagent/core"
	agentErrors "github.com/kart-io/goagent/errors"
	"github.com/kart-io/goagent/interfaces"
	"github.com/kart-io/goagent/utils"
)

// FileCompressionTool 处理文件压缩和解压操作
type FileCompressionTool struct {
	config *FileToolConfig
}

// NewFileCompressionTool 创建文件压缩工具
func NewFileCompressionTool(config *FileToolConfig) *FileCompressionTool {
	if config == nil {
		config = DefaultFileToolConfig()
	}
	return &FileCompressionTool{
		config: config,
	}
}

// Name 返回工具名称
func (t *FileCompressionTool) Name() string {
	return "file_compression"
}

// Description 返回工具描述
func (t *FileCompressionTool) Description() string {
	return "Compress and decompress files using gzip or zip formats"
}

// ArgsSchema 返回参数 JSON Schema
func (t *FileCompressionTool) ArgsSchema() string {
	schema := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"operation": map[string]interface{}{
				"type":        "string",
				"enum":        []string{"compress", "decompress"},
				"description": "Compression operation: compress or decompress",
			},
			"path": map[string]interface{}{
				"type":        "string",
				"description": "File path to compress/decompress",
			},
			"destination": map[string]interface{}{
				"type":        "string",
				"description": "Destination path (optional, auto-generated if not provided)",
			},
			"options": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"compression": map[string]interface{}{
						"type":        "string",
						"enum":        []string{"gzip", "zip"},
						"default":     "gzip",
						"description": "Compression format",
					},
				},
			},
		},
		"required": []string{"operation", "path"},
	}

	schemaJSON, _ := json.Marshal(schema)
	return string(schemaJSON)
}

// Execute 执行文件压缩操作
func (t *FileCompressionTool) Execute(ctx context.Context, input *interfaces.ToolInput) (*interfaces.ToolOutput, error) {
	params, err := t.parseInput(input.Args)
	if err != nil {
		return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "invalid input: %v", err)
	}

	// 验证路径安全性
	if params.Path, err = resolveToolPath(t.config, params.Path); err != nil {
		return &interfaces.ToolOutput{
			Result: map[string]interface{}{
				"success": false,
				"error":   err.Error(),
			},
			Error: err.Error(),
		}, err
	}

	// 根据操作类型执行
	var result interface{}
	switch params.Operation {
	case "compress":
		result, err = t.compressFile(ctx, params)
	case "decompress":
		result, err = t.decompressFile(ctx, params)
	default:
		return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "unsupported operation %q", params.Operation)
	}

	if err != nil {
		return nil, err
	}

	return &interfaces.ToolOutput{
		Result:  result,
		Success: true,
	}, nil
}

// Invoke 实现 Runnable 接口
func (t *FileCompressionTool) Invoke(ctx context.Context, input *interfaces.ToolInput) (*interfaces.ToolOutput, error) {
	return t.Execute(ctx, input)
}

// Stream 实现 Runnable 接口
func (t *FileCompressionTool) Stream(ctx context.Context, input *interfaces.ToolInput) (<-chan agentcore.StreamChunk[*interfaces.ToolOutput], error) {
	ch := make(chan agentcore.StreamChunk[*interfaces.ToolOutput])
	go func() {
		defer close(ch)
		output, err := t.Execute(ctx, input)
		if err != nil {
			ch <- agentcore.StreamChunk[*interfaces.ToolOutput]{Error: err}
		} else {
			ch <- agentcore.StreamChunk[*interfaces.ToolOutput]{Data: output}
		}
	}()
	return ch, nil
}

// Batch 实现 Runnable 接口
func (t *FileCompressionTool) Batch(ctx context.Context, inputs []*interfaces.ToolInput) ([]*interfaces.ToolOutput, error) {
	outputs := make([]*interfaces.ToolOutput, len(inputs))
	for i, input := range inputs {
		output, err := t.Execute(ctx, input)
		if err != nil {
			return nil, err
		}
		outputs[i] = output
	}
	return outputs, nil
}

// Pipe 实现 Runnable 接口
func (t *FileCompressionTool) Pipe(next agentcore.Runnable[*interfaces.ToolOutput, any]) agentcore.Runnable[*interfaces.ToolInput, any] {
	return nil
}

// WithConfig 实现 Runnable 接口
func (t *FileCompressionTool) WithConfig(config agentcore.RunnableConfig) agentcore.Runnable[*interfaces.ToolInput, *interfaces.ToolOutput] {
	return t
}

// compressFile 压缩文件
func (t *FileCompressionTool) compressFile(ctx context.Context, params *fileParams) (interface{}, error) {
	compression := params.Options.Compression
	if compression == "" {
		compression = "gzip"
	}

	suffix, ok := compressSuffix[compression]
	if !ok {
		return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "unsupported compression format %q", compression)
	}
	outputPath := params.Destination
	if outputPath == "" {
		outputPath = params.Path + suffix
	}
	outputPath, err := resolveToolPath(t.config, outputPath)
	if err != nil {
		return nil, err
	}

	if compression == "zip" {
		return t.compressZip(params.Path, outputPath)
	}
	return t.compressGzip(params.Path, outputPath)
}

// compressSuffix 列出支持的压缩格式及其默认输出后缀。
var compressSuffix = map[string]string{"gzip": ".gz", "zip": ".zip"}

// compressGzip 使用 gzip 压缩文件
func (t *FileCompressionTool) compressGzip(src, dst string) (interface{}, error) {
	// 打开源文件
	srcFile, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	defer utils.CloseQuietly(srcFile)

	var written int64
	dstInfo, err := writeFileAtomic(dst, 0o666, func(f *os.File) error {
		gz := gzip.NewWriter(f)
		n, err := io.Copy(gz, srcFile)
		if err != nil {
			return err
		}
		written = n
		return gz.Close()
	})
	if err != nil {
		return nil, err
	}

	srcInfo, _ := os.Stat(src)

	return map[string]interface{}{
		"success": true,
		"result":  "File compressed successfully",
		"info": map[string]interface{}{
			"source":            src,
			"destination":       dst,
			"original_size":     srcInfo.Size(),
			"compressed_size":   dstInfo.Size(),
			"compression_ratio": float64(dstInfo.Size()) / float64(srcInfo.Size()),
			"bytes_written":     written,
		},
	}, nil
}

// compressZip 使用 zip 压缩文件
func (t *FileCompressionTool) compressZip(src, dst string) (interface{}, error) {
	info, err := os.Stat(src)
	if err != nil {
		return nil, err
	}

	dstInfo, err := writeFileAtomic(dst, 0o666, func(f *os.File) error {
		zipWriter := zip.NewWriter(f)
		if info.IsDir() {
			// 目标在被打包的目录内时，正在写的临时文件也会被遍历到，须跳过。
			self, err := f.Stat()
			if err != nil {
				return err
			}
			if err := filepath.Walk(src, func(path string, info os.FileInfo, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if os.SameFile(info, self) {
					return nil
				}
				return t.addFileToZip(zipWriter, path, info, src)
			}); err != nil {
				return err
			}
		} else {
			writer, err := zipWriter.Create(filepath.Base(src))
			if err != nil {
				return err
			}
			file, err := os.Open(src)
			if err != nil {
				return err
			}
			defer utils.CloseQuietly(file)
			if _, err := io.Copy(writer, file); err != nil {
				return err
			}
		}
		return zipWriter.Close()
	})
	if err != nil {
		return nil, err
	}

	return map[string]interface{}{
		"success": true,
		"result":  "File compressed successfully",
		"info": map[string]interface{}{
			"source":          src,
			"destination":     dst,
			"compressed_size": dstInfo.Size(),
		},
	}, nil
}

// writeFileAtomic 先写同目录临时文件再改名到 dst：中途失败（如子项越界被拒）既不留半成品，也不破坏已有的 dst。
// 已有 dst 时须可写并沿用其权限，否则按 perm 新建并受 umask 约束，与直接创建 dst 一致。
// write 须自行关闭其上层写入器（gzip/zip 关闭时才写出尾部），返回的大小因此是完整文件的大小。
func writeFileAtomic(dst string, perm fs.FileMode, write func(*os.File) error) (os.FileInfo, error) {
	old, err := os.Lstat(dst)
	overwrite := err == nil && old.Mode().IsRegular()
	if overwrite {
		// 改名不看目标自身的写权限，先按直接写入的规则探测，只读文件仍不可覆盖。
		probe, err := os.OpenFile(dst, os.O_WRONLY, 0)
		if err != nil {
			return nil, err
		}
		_ = probe.Close()
	}

	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return nil, err
	}
	// 临时名不带原名，原名接近文件名长度上限时也不会超长。
	name := filepath.Join(filepath.Dir(dst), ".tmp-"+hex.EncodeToString(suffix[:]))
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
	if overwrite {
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

// addFileToZip 将单个文件添加到 zip 归档中
func (t *FileCompressionTool) addFileToZip(zipWriter *zip.Writer, path string, info os.FileInfo, baseDir string) error {
	// 打包时 os.Open 会跟随链接，子项（含符号链接与硬链接）须与入口路径一样受根目录约束。
	if err := validatePath(t.config, path); err != nil {
		return err
	}

	// 创建头部
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}

	header.Name, _ = filepath.Rel(baseDir, path)
	if info.IsDir() {
		header.Name += "/"
	}

	// 创建写入器
	writer, err := zipWriter.CreateHeader(header)
	if err != nil {
		return err
	}

	// 复制文件内容
	if !info.IsDir() {
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		defer utils.CloseQuietly(file)
		if _, err = io.Copy(writer, file); err != nil {
			return err
		}
	}

	return nil
}

// decompressFile 解压文件
func (t *FileCompressionTool) decompressFile(ctx context.Context, params *fileParams) (interface{}, error) {
	// 检测压缩格式
	var compression string
	if params.Options.Compression != "" {
		compression = params.Options.Compression
	} else if strings.HasSuffix(params.Path, ".gz") {
		compression = "gzip"
	} else if strings.HasSuffix(params.Path, ".zip") {
		compression = "zip"
	} else {
		return nil, agentErrors.New(agentErrors.KindInvalidInput, "cannot detect compression format")
	}

	outputPath := params.Destination
	if outputPath == "" {
		outputPath = strings.TrimSuffix(params.Path, filepath.Ext(params.Path))
	}
	outputPath, err := resolveToolPath(t.config, outputPath)
	if err != nil {
		return nil, err
	}
	// 源文件无扩展名时默认输出名与源相同，解压会覆盖归档本身。
	if outputPath == params.Path {
		return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "output path %q is the archive itself", outputPath)
	}

	switch compression {
	case "gzip":
		return t.decompressGzip(params.Path, outputPath)
	case "zip":
		return t.decompressZip(params.Path, outputPath)
	default:
		return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "unsupported compression format %q", compression)
	}
}

// decompressGzip 解压 gzip 文件
func (t *FileCompressionTool) decompressGzip(src, dst string) (interface{}, error) {
	// 打开源文件
	srcFile, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	defer utils.CloseQuietly(srcFile)

	// 创建 gzip 读取器
	gz, err := gzip.NewReader(srcFile)
	if err != nil {
		return nil, err
	}
	defer utils.CloseQuietly(gz)

	budget := t.newExtractBudget()
	var written int64
	if _, err := writeFileAtomic(dst, 0o666, func(f *os.File) error {
		n, err := budget.copy(f, gz)
		written = n
		return err
	}); err != nil {
		return nil, err
	}

	return map[string]interface{}{
		"success": true,
		"result":  "File decompressed successfully",
		"info": map[string]interface{}{
			"source":        src,
			"destination":   dst,
			"bytes_written": written,
		},
	}, nil
}

// decompressZip 解压 zip 文件
func (t *FileCompressionTool) decompressZip(src, dst string) (interface{}, error) {
	reader, err := zip.OpenReader(src)
	if err != nil {
		return nil, err
	}
	defer utils.CloseQuietly(reader)

	maxEntries := t.config.maxExtractEntries()
	if len(reader.File) > maxEntries {
		return nil, agentErrors.Newf(agentErrors.KindInvalidInput, "archive has %d entries, exceeds limit %d", len(reader.File), maxEntries)
	}

	// 创建目标目录
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return nil, err
	}

	budget := t.newExtractBudget()
	filesExtracted := 0
	for _, file := range reader.File {
		if err := t.extractZipFile(file, dst, budget); err != nil {
			return nil, err
		}
		if !file.FileInfo().IsDir() {
			filesExtracted++
		}
	}

	return map[string]interface{}{
		"success": true,
		"result":  "Archive extracted successfully",
		"info": map[string]interface{}{
			"source":          src,
			"destination":     dst,
			"files_extracted": filesExtracted,
		},
	}, nil
}

// extractZipFile 解压单个 zip 文件条目
func (t *FileCompressionTool) extractZipFile(file *zip.File, destDir string, budget *extractBudget) error {
	if !filepath.IsLocal(file.Name) {
		return agentErrors.Newf(agentErrors.KindPermissionDenied, "zip entry %q escapes destination", file.Name)
	}
	path := filepath.Join(destDir, file.Name)
	// 解压目录内已有的链接也可能把条目带出根目录。
	if err := validatePath(t.config, path); err != nil {
		return err
	}

	mode := file.Mode()
	if mode.IsDir() {
		return budget.mkdirAll(path)
	}
	// 归档可以不含目录条目。
	if err := budget.mkdirAll(filepath.Dir(path)); err != nil {
		return err
	}

	fileReader, err := file.Open()
	if err != nil {
		return err
	}
	defer utils.CloseQuietly(fileReader)

	_, err = writeFileAtomic(path, mode.Perm()&0o666, func(f *os.File) error {
		_, err := budget.copy(f, fileReader)
		return err
	})
	return err
}

// extractBudget 限制一次解压实际写出的总字节数与新建的目录数。字节按真实读出的数据计，不信归档头里声明的大小；
// 目录单独计数，因为一个条目名就能建出上千层目录。
type extractBudget struct {
	limit, remaining int64
	dirLimit, dirs   int
}

func (t *FileCompressionTool) newExtractBudget() *extractBudget {
	limit := t.config.maxFileSize()
	dirLimit := t.config.maxExtractEntries()
	return &extractBudget{limit: limit, remaining: limit, dirLimit: dirLimit, dirs: dirLimit}
}

// mkdirAll 先数出 dir 中尚不存在的层数并扣减目录额度，再建目录。
func (b *extractBudget) mkdirAll(dir string) error {
	missing := 0
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		missing++
		if filepath.Dir(d) == d {
			break
		}
	}
	if missing > b.dirs {
		return agentErrors.Newf(agentErrors.KindInvalidInput, "archive creates more than %d directories", b.dirLimit)
	}
	b.dirs -= missing
	return os.MkdirAll(dir, 0o755)
}

// copy 从 r 复制到 w，写出量超过剩余额度即报错。
func (b *extractBudget) copy(w io.Writer, r io.Reader) (int64, error) {
	n, err := io.Copy(w, io.LimitReader(r, b.remaining+1))
	if err != nil {
		return n, err
	}
	if n > b.remaining {
		b.remaining = 0
		return n, agentErrors.Newf(agentErrors.KindInvalidInput, "archive expands beyond limit of %d bytes", b.limit)
	}
	b.remaining -= n
	return n, nil
}

// parseInput 解析输入参数
func (t *FileCompressionTool) parseInput(input interface{}) (*fileParams, error) {
	var params fileParams

	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}

	if err := json.Unmarshal(data, &params); err != nil {
		return nil, err
	}

	return &params, nil
}
