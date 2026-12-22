// serve.go —— `serve` 命令：把插件自己的仪表盘以回环 HTTP 暴露给 gateway 反代（W3-61/W3-66）。
//
// 契约要点（protocol/docs/PLUGIN_PROTOCOL.md、meta.Slot）：
//   - 只监听 127.0.0.1（cli.ListenLoopback 硬拒 0.0.0.0），端口缺省 0；
//   - 绑定成功后往 stdout 写**一条** serve-ready 帧，之后 stdout 不再输出；
//   - 页面资源必须用**相对路径**（gateway 剥 /ext/<id> 前缀后根绝对路径会 404）。
package main

import (
	"embed"
	"io/fs"
	"net/http"
	"os"
	"time"

	"wild-work3/main/agent-hook/internal/tools"
	"wild-work3/main/protocol/cli"
)

//go:embed ui
var uiFS embed.FS

// runServe 起仪表盘 HTTP 服务（`agent-hook serve --listen 127.0.0.1:0`）。
//
// 页面内容 = 工具总线（开关 + 调用台账）：页面内相对路径请求本插件 serve 的
// /api/tools*（由 gateway 的 /ext/agent/* 反代到本插件），不再走 core。
func runServe(listen, dataDir string) error {
	ln, addr, err := cli.ListenLoopback(listen)
	if err != nil {
		return err
	}
	sub, err := fs.Sub(uiFS, "ui")
	if err != nil {
		_ = ln.Close()
		return err
	}
	mux := http.NewServeMux()
	// /healthz：纯本地、无副作用探针（gateway webproc 用它判活）
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	// 工具总线 HTTP 面（W3-95）：/tools/*、/tool_downloads/*、/api/tools*。
	log := newLogger(dataDir)
	ts := &tools.Server{Store: tools.NewStore(dataDir), CoreURL: os.Getenv("WW3_CORE_URL"), Logf: log.Infof}
	ts.Routes(mux)
	mux.Handle("/", http.FileServer(http.FS(sub)))
	defer log.Close()
	log.Infof("仪表盘 serve 就绪 %s", addr)
	return cli.ServeWeb(ln, addr, mux, log, 3*time.Second)
}
