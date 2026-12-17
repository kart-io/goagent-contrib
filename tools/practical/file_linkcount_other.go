//go:build !unix

package practical

import "io/fs"

// linkCount 在无法取得硬链接数的平台上返回 1，即不做硬链接检查。
func linkCount(fs.FileInfo) uint64 { return 1 }
