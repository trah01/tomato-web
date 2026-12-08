package webassets

import (
	"embed"
	"io/fs"
	"path"
	"strings"
)

//go:embed pages/*.html styles/*.css scripts/*.js scripts/common/*.js scripts/desktop/*.js scripts/reader/*.js sync/*.js images/*.png
var rawFS embed.FS

var assetDirs = []string{"styles", "scripts", "scripts/common", "scripts/desktop", "scripts/reader", "sync", "images", "pages"}

// StaticFS 返回扁平化的静态资源文件系统，使 /site-settings.css、/home-settings.js
// 和各类图片保持原有的根路径访问方式。
func StaticFS() fs.FS {
	return flatFS{}
}

// ReadPage 读取指定名称的 HTML 页面（例如 "home.html"、"index.html"）。
func ReadPage(name string) ([]byte, error) {
	return fs.ReadFile(rawFS, path.Join("pages", path.Base(name)))
}

type flatFS struct{}

func (flatFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) || name == "." || strings.Contains(name, "/") {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	for _, dir := range assetDirs {
		f, err := rawFS.Open(path.Join(dir, name))
		if err == nil {
			return f, nil
		}
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}
