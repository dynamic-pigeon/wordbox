// Package web 内嵌 React 构建产物（web/ 目录执行 npm run build 后生成到 dist/）。
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Dist 返回前端静态文件系统。
func Dist() (fs.FS, error) {
	return fs.Sub(dist, "dist")
}
