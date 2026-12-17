//go:build unix

package practical

import (
	"io/fs"
	"syscall"
)

// linkCount 返回文件的硬链接数。
func linkCount(info fs.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Nlink)
	}
	return 1
}
