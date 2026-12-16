// Package web はメイン画面の静的ファイルを提供する。
package web

import (
	"embed"
	"io/fs"
)

// static/vendor には Docker ビルド時（または scripts/fetch-vendor.sh）で Video.js を配置する。
//
//go:embed all:static
var files embed.FS

// Static は画面用の静的ファイルを返す（ルートに index.html を含む）。
func Static() fs.FS {
	sub, err := fs.Sub(files, "static")
	if err != nil {
		panic(err)
	}
	return sub
}
