// gateway 宿主框架（UI 平台化）：embed 自身 Web 资产，挂 /shell/*、/gw/ui/* 与 /。
package main

import (
	"embed"
	"io/fs"
	"net/http"
)

// pluginRouteHandler 由 main 注入：命中 manifest.http_routes 时原路径反代到插件 serve（W3-95）。
var pluginRouteHandler func(w http.ResponseWriter, r *http.Request) bool

//go:embed all:web
var shellFS embed.FS

// shellRoutes 把 gateway 宿主框架挂到 mux：
//   - `/` 与 `/index.html` → 宿主 index.html；
//   - `/shell/*` → web/ 根下的静态资产（shell.js/shell.css/page.css/plugins.js/gw-settings.js/logo/favicon…）；
//   - `/gw/ui/*` → web/ui/* 页面（插件管理页/网关设置页）。
//
// 注意 /gw/ui/layout、/gw/ui/ensure、/gw/ui/status/ 是**更具体的模式**，先于这里的
// /gw/ui/ 子树挂载（ServeMux 按最长前缀匹配，不受注册顺序影响）。
func shellRoutes(mux *http.ServeMux) {
	root, err := fs.Sub(shellFS, "web")
	if err != nil {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "宿主资产未嵌入: "+err.Error(), http.StatusInternalServerError)
		})
		return
	}

	// /shell/* → web 根
	mux.Handle("/shell/", http.StripPrefix("/shell/", http.FileServer(http.FS(root))))

	// /gw/ui/* → web/ui/*（gateway 自己的标签页资源）
	uiSub, _ := fs.Sub(root, "ui")
	mux.Handle("/gw/ui/", http.StripPrefix("/gw/ui/", http.FileServer(http.FS(uiSub))))

	// / 与 /index.html → 宿主；其余未匹配路径先查插件通用 HTTP 路由（manifest.http_routes，W3-95）。
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if pluginRouteHandler != nil {
			if pluginRouteHandler(w, r) {
				return
			}
		}
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			http.NotFound(w, r)
			return
		}
		b, err := fs.ReadFile(root, "index.html")
		if err != nil {
			http.Error(w, "宿主 index.html 缺失", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(b)
	})
}
