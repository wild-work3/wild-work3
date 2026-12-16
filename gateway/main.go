package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"wild-work3/main/appconfig"
	"wild-work3/main/gateway/internal/gw"
	"wild-work3/main/gateway/internal/ipc"
	"wild-work3/main/gateway/internal/proxy"
	"wild-work3/main/gateway/internal/registry"
	"wild-work3/main/gateway/internal/store"
	"wild-work3/main/gateway/internal/tools"
	"wild-work3/main/gateway/internal/tray"
	"wild-work3/main/gateway/internal/v1"
	"wild-work3/main/gateway/internal/webproc"
	"wild-work3/main/protocol/chat"
	"wild-work3/main/protocol/cli"
	"wild-work3/main/rules"
	"wild-work3/main/rules/ruleset"
)

const gatewayVersion = "0.9.5"

// protocolVersion 当前 IPC 协议版本（版本门比较基准，与 main/protocol 保持一致）。
const protocolVersion = 1

// 缺省分发位置（W3-48 v2）：注册表 = 平铺注册文件的独立仓，一次 tarball 全拿。
//
// 包体不在注册表仓：注册文件只给 `repo` + `version`，由发布页（tags.atom / expanded_assets）定位。
const (
	defaultRegistryRepo = "wild-work3/ww3-ext-registry"
	defaultRegistryRef  = "main"
)

// defaultProxies 国内可达的 release 资产代理（实测同一条 URL 直连/gh-proxy/ghfast 均通 206）。
var defaultProxies = []string{"https://gh-proxy.com/", "https://ghfast.top/"}

// wild-work3（gateway）：本工具唯一对外 origin。
//
//	/v1/*   对外三协议（Chat / Responses / Anthropic）
//	/gw/*   gateway 管理面（版本/插件商店/安装/升级/回滚/卸载/更新）
//	/core/* → core 管理面（剥离前缀反代到 core 的 /api/*）
//	/ext/<id>/* → 插件自定义 UI
//	/        反代到 core 的 Web UI（静态资产在 core，W3-37 定案 1）
//
// 边界：gateway 不内嵌默认规则表、不读 core 的配置段（W3-37），依赖由 deps_test.go 守住。
//
// 模式（都能直接命令行使用，便于分层联调）：
//
//	serve   默认。启动 core 子进程 + 对外 HTTP
//	chat    命令行直接对话（走 gateway→core IPC，与 /v1 同一条链路）
//	status  探活：core IPC ping + core 管理面 health + gateway 自身版本
//	models  经 core 管理面列出模型
func main() {
	app := cli.NewApp("wild-work3", "wild-work3 网关（对外三协议 + 管理面 + 插件商店）", "serve")

	cServe := app.Cmd("serve", "启动网关：拉起 core 子进程 + 对外 HTTP（默认）")
	listen := cServe.Str("listen", "", "对外监听地址（默认读配置，否则 127.0.0.1:7863）")
	coreExe := cServe.Str("core", defaultCoreExe(), "core 可执行文件路径")
	// --trace 由 cli 外壳统一处理（全组件通用调试开关，W3-59），这里不再单独注册。
	dataDir := cServe.Str("data", defaultDataDir(), "数据目录")
	pluginsDir := cServe.Str("plugins", defaultPluginsDir(), "插件目录")
	registryRepo := cServe.Str("registry", "", "插件注册表仓（owner/repo，取 codeload tarball 枚举根目录注册文件；缺省读配置，否则 "+defaultRegistryRepo+"）")
	registryRef := cServe.Str("registry-ref", "", "注册表仓的分支/tag/commit（缺省读配置，否则 "+defaultRegistryRef+"）")
	proxies := cServe.StrList("proxy", "下载代理前缀（可重复传，与直连并发竞速；缺省读配置，否则内置两个）")
	noTray := cServe.Bool("no-tray", false, "无头模式：不创建托盘图标（服务/无桌面环境）")

	// W3-38：gateway 不参与自动升级，所手改路径必须能在命令行上直接拿到。
	app.SetVersion(func() string {
		self := selfExe()
		return fmt.Sprintf("wild-work3 gateway %s｜IPC 协议 %d｜core 可执行=%s\n手动升级：先停进程，把 %s 改名（+%s.old）再放入新文件；\n期望包位：https://github.com/%s/releases",
			gatewayVersion, protocolVersion, absPath(defaultCoreExe()), filepath.Base(self), filepath.Base(self), defaultRegistryRepo)
	})

	cChat := app.Cmd("chat", "命令行直接对话（走 gateway→core IPC，与 /v1 同一条链路）")
	chatModel := cChat.Str("model", os.Getenv("WW3_MODEL"), "模型名")
	chatPrompt := cChat.Str("prompt", "你好，请用一句话自我介绍", "提示词")
	cChatData := cChat.Str("data", defaultDataDir(), "数据目录")
	cChatCore := cChat.Str("core", defaultCoreExe(), "core 可执行文件路径")
	cChatPlugins := cChat.Str("plugins", defaultPluginsDir(), "插件目录")

	cStatus := app.Cmd("status", "分层探活：core IPC → core 管理面 → gateway 版本")
	statusData := cStatus.Str("data", defaultDataDir(), "数据目录")
	statusCore := cStatus.Str("core", defaultCoreExe(), "core 可执行文件路径")
	statusPlugins := cStatus.Str("plugins", defaultPluginsDir(), "插件目录")

	cModels := app.Cmd("models", "经 core 管理面列出各渠道模型")
	modelsData := cModels.Str("data", defaultDataDir(), "数据目录")
	modelsCore := cModels.Str("core", defaultCoreExe(), "core 可执行文件路径")
	modelsPlugins := cModels.Str("plugins", defaultPluginsDir(), "插件目录")

	cmd, err := app.Parse(os.Args[1:])
	if err != nil {
		if err == cli.ErrHelp {
			return
		}
		// 用法错误（未知命令 / 本命令不认的开关）退 2，与 WEB_CLI_CONTRACT 的 usage_error 对齐（W3-57 D5）；
		// 外壳已把详细手册打到 stdout，这里只补一行错因到 stderr。
		l.Errorf("用法错误: %v", err)
		fmt.Fprintf(os.Stderr, "[gateway] %v\n", err)
		os.Exit(2)
	}

	data := absPath(*dataDir)
	if data == "" {
		data = absPath(cli.ResolveData(""))
	}
	plugins := absPath(*pluginsDir)
	if plugins == "" {
		plugins = filepath.Join(data, "plugins")
	}
	if err := os.MkdirAll(data, 0o755); err != nil {
		fatal("创建数据目录失败: %v", err)
	}
	if err := os.MkdirAll(plugins, 0o755); err != nil {
		fatal("创建插件目录失败: %v", err)
	}

	log, err := cli.NewLogger("gateway", cli.LogPath(data, "gateway"))
	if err != nil {
		log = nil
	}
	if log != nil {
		defer log.Close()
	}
	l = log
	l.Infof("启动 gateway v%s command=%s", gatewayVersion, cmd.CmdName())
	gwDataDir = data // 规则热重载要读 <data>/config.json

	// 先建配置存储，再算监听与 core 地址：W3-37 定案 2 把「core 听哪里」的决定权交给 gateway，
	// gateway 不再读 core 的配置段（原 readCoreBase/listenOf 已删，顺带消掉「gateway 必须抢先迁移 core 段」的时序 hack）。
	cfgStore := newGWConfig(data) // 可热更新的 gateway 配置（管理口令/API Key/监听/core_listen）
	// 调试级别（W3-87 三级）：**入口唯一决定**，然后 export 给子进程。
	//
	// 优先级（用户定案）：
	//	CLI `--trace <level>`  >  config.json 的 trace_level  >  环境变量 WW3_TRACE
	//
	// · CLI 显式给了（TraceFromCLI）——最高，不被动。
	// · 否则以配置为准——**包括 off**：配置写 off 时必须能盖掉环境里残留的
	//   WW3_TRACE=verbose，否则用户点了「关闭」还永远 verbose 落明文凭据
	//   （旧写法 `if lvl != TraceOff` 就漏了这一路）。
	// · 配置没写（空/缺失）—— 保留环境变量/CLI 的取值（即入口透传）。
	if !cli.TraceFromCLI() {
		if g := cfgStore.Get(); g.TraceLevel != "" || g.Trace || g.Debug {
			cli.SetTraceLevel(g.traceLevel())
		}
	}

	// 监听地址：命令行 > 配置文件 > 默认
	listenAddr := *listen
	if listenAddr == "" {
		listenAddr = cfgStore.Get().Listen
	}
	if listenAddr == "" {
		listenAddr = defaultGWListen
	}
	// 首次启动把生效监听写回配置，便于面板区分「已保存」与「实际生效」。
	if cfgStore.Get().Listen == "" {
		_ = cfgStore.Update(func(c *gatewayConfig) { c.Listen = listenAddr })
	}
	coreAddr := coreAddrFor(cfgStore.Get(), listenAddr)
	coreIPC := newCoreIPC(*coreExe, data, plugins, coreAddr, listenAddr)
	coreBase := "http://" + coreAddr

	switch cmd.CmdName() {
	case "chat":
		addr := coreAddrFor(loadGWSection(*cChatData), "")
		runChat(newCoreIPC(*cChatCore, *cChatData, *cChatPlugins, addr, ""), "http://"+addr, *chatModel, *chatPrompt)
		return
	case "status":
		addr := coreAddrFor(loadGWSection(*statusData), "")
		runStatus(newCoreIPC(*statusCore, *statusData, *statusPlugins, addr, ""), "http://"+addr)
		return
	case "models":
		addr := coreAddrFor(loadGWSection(*modelsData), "")
		runModels(newCoreIPC(*modelsCore, *modelsData, *modelsPlugins, addr, ""))
		return
	}

	// ---- serve ----
	// core 生命周期（W3-37 附带修复 1，P0）：不再一次性 Start，而是后台监督 + 退避重启。
	// 原行为：core 异常退出后 /core/* 恒 502、/v1/* 漏内部串，永不自愈。
	coreIPC.OnState(func(format string, a ...any) { l.Infof(format, a...) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go coreIPC.Supervise(ctx)

	// 规则引擎 Pass A（W3-37 定案 3 已修正）：默认表（developer→system + 出站脱敏 sanitize）
	// 全是**无 scope 的 Pass A 规则**，而 Pass A 由 gateway 执行——默认表就该由 gateway 内嵌，
	// 不再向 core 拉取（那只是无谓耦合 + 启动期 HTTP 空转重试）。
	// 用户覆盖段（config.json 的 rules 段）仍由 core 拥有（它承载 Pass B 的 channel 规则），
	// gateway 只读自己的本地合并结果；规则热更新走 /gw/rules/reload 时重新读 config.json。
	initRules(data)

	h := &v1.Handler{IPC: coreIPC, KeyFn: func() string { return cfgStore.Get().APIKey }, CoreBase: coreBase,
		Version: map[string]string{"gateway": gatewayVersion},
		Trace:   cli.Trace(data, "gateway"), // WW3_TRACE=1 时落请求/响应（W3-59）
		Log:     log} // /v1/models 取不到某些渠道时记一条，避免"静默缺模型"

	st := store.New(plugins)
	gws := &gw.Server{Store: st, Version: map[string]string{"gateway": gatewayVersion, "protocol": strconv.Itoa(protocolVersion)},
		Dist:   distFor(cfgStore.Get(), *registryRepo, *registryRef, *proxies),
		OnQuit: func() { shutdown(coreIPC) }}
	gws.CoreVersionFn = func() map[string]string { return map[string]string{"core": coreVersionIPC(coreIPC)} }
	// 商店「已安装/版本」以 core 的发现结果为准（W3-58 安装树无 manifest.json，手工摆盘无本地 meta）
	gws.CorePluginsFn = func() map[string]gw.CorePlugin { return corePluginsIPC(coreIPC) }
	// core 更新应用要用：exe 路径、停 core 并等它真退出、替换后重新拉起（W3-38）
	gws.CoreExe = absPath(*coreExe)
	gws.GatewayExe = selfExe()
	gws.UpdateDir = filepath.Join(data, "updates")
	gws.HaltCore = func() error { return coreIPC.Halt(10 * time.Second) }
	gws.StartCore = func() {
		if err := coreIPC.Resume(context.Background()); err != nil {
			l.Errorf("重新拉起 core 失败: %v", err)
		}
	}
	gws.ReloadFn = func() {
		// 插件目录变更后重扫：杀掉 core 让监督循环立即重拉（Restart 不置 stopped）。
		coreIPC.Restart()
		// UI 平台化：插件装卸/升级后，等 core 重扫完再同步插件 Web 启动快照。
		go func() {
			time.Sleep(1500 * time.Millisecond)
			if err := ui.refreshPluginWeb(); err != nil {
				l.Infof("同步插件 Web 快照失败（将退避重试）: %v", err)
			}
		}()
	}

	// UI 平台化：gateway 独管插件 Web serve 进程（按需启动 + 10 分钟空闲回收）。
	ui = &uiRT{wpm: webproc.New(data, log), coreBase: func() string { return coreBase }}
	go ui.pluginWebLoop(ctx)

	mux := http.NewServeMux()
	h.Routes(mux)
	gws.Routes(mux)
	// 插件工具总线（agent-facing，W3-61 技能注入）：/tools/* 走 IPC 调 core（不绕 HTTP 回环）。
	(&tools.Handler{IPC: coreIPC}).Routes(mux)
	// gateway 安全/生命周期端点（登录、会话、状态、配置、自启）
	mux.HandleFunc("/gw/session", gwSession(cfgStore))
	mux.HandleFunc("/gw/login", gwLogin(cfgStore))
	mux.HandleFunc("/gw/logout", gwLogout())
	mux.HandleFunc("/gw/state", gwStateHandler(cfgStore, listenAddr))
	mux.HandleFunc("/gw/secret", gwSecretHandler(cfgStore))
	mux.HandleFunc("/gw/config", gwConfigHandler(cfgStore, reloadRulesFromConfigSafe))
	// 规则重载入口：面板改完 rules 段（写盘走 /core/config/rules 反代）后，gateway 重读本地
	// config.json 的 rules 段（Pass A 默认表内嵌 gateway，用户覆盖段读磁盘），不必重启。
	mux.HandleFunc("/gw/rules/reload", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			jsonErr(w, http.StatusMethodNotAllowed, "方法不允许")
			return
		}
		n, err := reloadRulesFromConfig()
		if err != nil {
			jsonErr(w, http.StatusBadRequest, err.Error())
			return
		}
		jsonOut(w, map[string]any{"ok": true, "rules": n})
	})
	// UI 平台化：宿主加载插件 iframe 前先 ensure 启动 serve，或查询其状态。
	mux.HandleFunc("/gw/ui/layout", ui.uiLayoutHandler())
	mux.HandleFunc("/gw/ui/ensure", ui.uiEnsureHandler())
	mux.HandleFunc("/gw/ui/status/", ui.uiStatusHandler())

	px := &proxy.Proxy{
		CoreURL: proxy.ParseURL(coreBase),
		// /ext/<id>/* → 插件 serve（按需启动；未知/未声明 UI 的插件回 404）。
		ExtURL: ui.extTarget,
	}
	// /core/* 与 /ext/* 反代；/ 由 gateway 自己提供宿主框架（UI 平台化，取代旧的「/ → core Web UI」）。
	mux.Handle("/core/", px.Handler())
	mux.Handle("/ext/", px.Handler())
	shellRoutes(mux)

	// 健康探测端点（旧版 `GET /healthz` 无鉴权、`GET /status` 带鉴权）。
	// gateway 是唯一对外 origin，外部探活不应该需要 admin 口令，所以两者都豁免鉴权。
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		fmt.Fprint(w, `{"ok":true}`)
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		b, _ := json.Marshal(map[string]any{
			"ok": true, "gateway": gatewayVersion, "core": coreBase, "listen": listenAddr,
		})
		w.Write(b)
	})

	// 最外层再包 DrainBody：把 handler 没读完的请求体丢掉，否则 net/http 会在回包后直接关连接
	// （客户端 `ConnectionResetError 10054`，前端也会命中）。
	handler := hostCheck(listenAddr, gw.DrainBody(adminAuth(func() string { return cfgStore.Get().AdminPass }, mux)))
	srv := &http.Server{Addr: listenAddr, Handler: handler}
	l.Infof("监听 http://%s/ （core 管理面 %s）", listenAddr, coreBase)

	// 先确认端口能监听起来，再挂托盘：端口被占用时不应该先看到一个托盘图标再消失。
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		fatal("监听 %s 失败: %v", listenAddr, err)
	}

	// HTTP 在后台跑；主线程留给托盘消息循环（与旧版 wild-work.exe 一致）。
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		<-sigCh
		l.Infof("收到信号，退出")
		tray.Quit(3 * time.Second)
		shutdown(coreIPC)
		os.Exit(0)
	}()

	if *noTray {
		// 无头模式：服务/无桌面环境（SSH、Windows 服务、CI）
		if err := <-serveErr; err != nil && err != http.ErrServerClosed {
			fatal("HTTP 服务退出: %v", err)
		}
		shutdown(coreIPC)
		return
	}

	// 托盘（阻塞）。无桌面环境下 energye/systray 可能 panic，捕获后提示改用 --no-tray。
	func() {
		defer func() {
			if r := recover(); r != nil {
				fmt.Fprintf(os.Stderr, "托盘初始化失败: %v\n请改用 --no-tray 以无头模式运行\n", r)
				closeTray()
			}
		}()
		tray.Run(tray.Icon(), "wild-work3 — 渠道聚合网关", tray.Actions{
			OpenUI: func() { openBrowser(uiURL(listenAddr)) },
			OpenLog: func() {
				if err := openPath(cli.LogPath(data, "gateway")); err != nil {
					l.Errorf("打开日志失败: %v", err)
				}
			},
			Quit: func() {
				if askYesNo("wild-work3", "确定退出 wild-work3 吗？") {
					// 先摘托盘图标（NIM_DELETE 由托盘消息循环执行），直接 os.Exit 会留下幽灵图标。
					tray.Quit(3 * time.Second)
				}
			},
		})
	}()

	// Run 返回 = 托盘图标已回收（或被 --no-tray 以外的原因退出），停机清理。
	shutdown(coreIPC)
}

// 进程级日志（nil 时静默）。
var l *cli.Logger

// ui 是插件 Web 运行时（webproc 管理器），serve 模式初始化；CLI 模式为 nil。
var ui *uiRT

// shutdown 停机清理：停 core 子进程（core 自身回收其调起的渠道 worker）。
// 插件 Web serve 由 gateway 自己拉起，须在此级联回收（防孤儿进程）。
func shutdown(ci *ipc.CoreIPC) {
	ci.Stop()
	if ui != nil {
		ui.wpm.Shutdown()
	}
}

// runChat 命令行直接对话：走 gateway→core 的 IPC（与 /v1/chat/completions 完全同源）。
func runChat(coreIPC *ipc.CoreIPC, coreBase, model, prompt string) {
	if model == "" {
		// 从 core IPC 取第一个启用渠道的第一个模型（不再走 HTTP 回环）。
		for _, ch := range fetchChannelsIPC(coreIPC) {
			if !ch.Enabled || len(ch.Models) == 0 {
				continue
			}
			model = ch.Models[0]
			break
		}
		if model == "" {
			fatal("没有可用模型：请先配置渠道，或用 --model 指定")
		}
	}
	req := chat.GenerateRequest{
		Model:          model,
		Stream:         true,
		Messages:       []chat.ChatMessage{{Role: "user", Content: prompt}},
		ConversationID: "gw-cli",
	}
	l.Infof("chat 通过 IPC 调用 core: model=%s", model)
	var text strings.Builder
	usage, fallbackFrom, err := coreIPC.ChatStream(context.Background(), &req, func(name string, data json.RawMessage) error {
		var f map[string]any
		_ = json.Unmarshal(data, &f)
		switch name {
		case "text.delta", "reasoning.delta":
			s, _ := f["content"].(string)
			text.WriteString(s)
			os.Stdout.WriteString(s)
		case "tool_call.delta":
			l.Infof("  ← tool_call.delta %s", compactJSON(data))
		case "usage":
			l.Infof("  ← usage %s", compactJSON(data))
		case "error":
			l.Errorf("  ← error %s", compactJSON(data))
		}
		return nil
	})
	if err != nil {
		l.Errorf("chat 失败: %v", err)
		fail("chat 失败: %v", err)
	}
	if fallbackFrom != "" {
		l.Infof("[降级] %s -> %s", fallbackFrom, model)
	}
	if usage != nil {
		fmt.Fprintf(os.Stderr, "\n[结果] tokens=%d/%d 耗时=%dms 首字=%dms\n",
			usage.PromptTokens, usage.CompletionTokens, usage.TimeMs, usage.FirstTokenMs)
	} else {
		fmt.Fprintln(os.Stderr)
	}
}

// runStatus 分层探活：core IPC ping + gateway 版本。
func runStatus(coreIPC *ipc.CoreIPC, coreBase string) {
	out := map[string]any{"gateway": gatewayVersion, "protocol": 1, "core_base": coreBase}
	if cli, err := coreIPC.Client(context.Background()); err != nil {
		out["ipc_error"] = err.Error()
	} else if res, _, err := cli.Invoke(context.Background(), "ping", nil, nil); err != nil {
		out["ipc_error"] = err.Error()
	} else {
		out["ipc"] = compactJSON(res.Result)
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
	coreIPC.Stop()
}

// runModels 经 core IPC 列出模型。
func runModels(coreIPC *ipc.CoreIPC) {
	chans := fetchChannelsIPC(coreIPC)
	out := map[string]any{}
	for _, ch := range chans {
		if !ch.Enabled || len(ch.Models) == 0 {
			continue
		}
		out[ch.ChannelID] = ch.Models
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println(string(b))
}

// channelBrief core channels.list 的 IPC 返回条目。
type channelBrief struct {
	ChannelID string   `json:"channel_id"`
	Enabled   bool     `json:"enabled"`
	Models    []string `json:"models"`
}

// fetchChannelsIPC 经 IPC 取 core 已启用渠道的模型清单。
func fetchChannelsIPC(coreIPC *ipc.CoreIPC) []channelBrief {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := coreIPC.Invoke(ctx, "channels.list", nil)
	if err != nil || len(res.Result) == 0 {
		return nil
	}
	var v struct {
		Channels []channelBrief `json:"channels"`
	}
	if json.Unmarshal(res.Result, &v) != nil {
		return nil
	}
	return v.Channels
}

func compactJSON(raw json.RawMessage) string {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	if s, ok := v.(string); ok {
		return s // 字符串结果（如 ping → "pong"）直接返回，不要多一层引号
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// initRules 启动时加载 Pass A 规则：默认表内嵌 gateway + 用户 config.json rules 段按 ID 覆盖。
//
// Pass A（无 scope 的 sanitize/developer→system 规则）由 gateway 执行，默认表就该 gateway 内嵌——
// 不再向 core 拉取（W3-37 定案 3 的「默认表内嵌 core」已修正：那带来启动期 HTTP 空转重试与
// 无谓的 gateway→core 耦合；Pass B 的 channel 规则仍由 core 拥有用户段）。
// 失败只记日志不阻断启动（入站归一化仍生效），坏规则由 core 落盘时已拦截。
func initRules(dataDir string) {
	if n, err := loadRulesFromConfig(dataDir); err != nil {
		l.Errorf("Pass A 规则加载失败（入站脱敏已停用，请检查 config.json 的 rules 段）: %v", err)
	} else {
		l.Infof("Pass A 规则就绪：%d 条（默认表内嵌 gateway + 用户覆盖）", n)
	}
}

// reloadRulesFromConfig 重读 config.json 的 rules 段并热替换 Pass A 引擎（/gw/rules/reload、/gw/config 保存后）。
func reloadRulesFromConfig() (int, error) {
	// data 目录是全局的（main 里已算好），这里用包级变量避免在每个 handler 里传。
	return loadRulesFromConfig(gwDataDir)
}

// reloadRulesFromConfigSafe 忽略返回值的包装（onSaved 回调签名要求 func()）。
func reloadRulesFromConfigSafe() {
	if _, err := reloadRulesFromConfig(); err != nil {
		l.Errorf("Pass A 规则重载失败: %v", err)
	}
}

// gwDataDir 是 serve 模式下解析后的数据目录（initRules 前赋值，供热重载用）。
var gwDataDir string

// loadRulesFromConfig 读 <data>/config.json 的 rules 段，与 gateway 内嵌默认表合并后编译引擎。
func loadRulesFromConfig(dataDir string) (int, error) {
	f := appconfig.OpenData(dataDir)
	over, err := f.RuleOverrides()
	if err != nil {
		return 0, err
	}
	merged, err := rules.Merge(ruleset.Defaults, over)
	if err != nil {
		return 0, err
	}
	eng, err := rules.New(merged)
	if err != nil {
		return 0, err
	}
	v1.SetRules(eng)
	if l != nil {
		l.Infof("Pass A 规则已重载：%d 条", len(merged))
	}
	return len(merged), nil
}

// hostCheck 防 DNS rebinding（W3-16）：只接受本机 Host。
func hostCheck(listen string, next http.Handler) http.Handler {
	host, _, _ := net.SplitHostPort(listen)
	loopback := host == "127.0.0.1" || host == "localhost" || host == "::1"
	if !loopback {
		return next // 显式监听非本机时不校验（用户自担）
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Host
		if hp, _, err := net.SplitHostPort(h); err == nil {
			h = hp
		}
		switch h {
		case "127.0.0.1", "localhost", "::1", "[::1]":
			next.ServeHTTP(w, r)
		default:
			http.Error(w, "invalid host", http.StatusForbidden)
		}
	})
}

// gatewayConfig gateway 自身配置（安全与生命周期；业务策略在 config.json 的 core 段）。
type gatewayConfig struct {
	Listen     string `json:"listen,omitempty"`
	APIKey     string `json:"api_key"`
	AdminPass  string `json:"admin_password"`
	CoreListen string `json:"core_listen,omitempty"` // core 管理面监听（缺省 = 对外端口 +1）
	// 调试级别（W3-87 三级，取代早先并存的 trace/debug 两个布尔）：
	//   off（缺省）/ on（只提日志级别，不含正文与凭据，可长期开）/ verbose（再加完整报文落盘）。
	// 修改后**重启 gateway 才生效**（级别在启动时快照并传给 core 与全部插件）。
	TraceLevel string `json:"trace_level,omitempty"`
	// Trace/Debug 是历史字段，仅供一次性的配置迁移读取（见 traceLevel()）。
	Trace bool `json:"trace,omitempty"`
	Debug bool `json:"debug,omitempty"`

	// 分发与更新（W3-48 v2）：注册表仓 / 分支 / 代理 / 缓存时长。
	// 一律「CLI > env > 本段 > 内置默认」，且 CLI/env 不落盘。
	RegistryRepo    string   `json:"registry_repo,omitempty"`
	RegistryRef     string   `json:"registry_ref,omitempty"`
	DownloadProxies []string `json:"download_proxies,omitempty"`
	IndexTTLMin     int      `json:"index_ttl_min,omitempty"`

	// GitHubBase/CodeloadBase 发布页与 tarball 的基址（生产留空 = https://github.com / codeload）。
	// 只给离线夹具与 mock 上游用：e2e 要覆盖「按版本号定位发布包」就必须能把发布页指到本机。
	GitHubBase   string `json:"github_base,omitempty"`
	CodeloadBase string `json:"codeload_base,omitempty"`
}

// defaultGWListen gateway 缺省对外监听（core 缺省听 7864 = 此端口 +1）。
const defaultGWListen = "127.0.0.1:7863"

// coreAddrFor 算 core 的管理面监听地址（W3-37 定案 2）。
//
// 优先级：gateway 段 core_listen > gateway 生效端口 +1。地址一律由 gateway 算好后 --listen 下发，
// gateway 不再读 core 的配置段；core 侧另有 forceLoopback 傅底（只听回环）。
func coreAddrFor(c gatewayConfig, gwListen string) string {
	if c.CoreListen != "" {
		return c.CoreListen
	}
	if gwListen == "" {
		gwListen = c.Listen
	}
	if gwListen == "" {
		gwListen = defaultGWListen
	}
	host, port, err := net.SplitHostPort(gwListen)
	if err != nil {
		return "127.0.0.1:7864"
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return "127.0.0.1:7864"
	}
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		host = "127.0.0.1" // core 只听回环（对外只经 gateway 反代）
	}
	return net.JoinHostPort(host, strconv.Itoa(n+1))
}

// newCoreIPC 按统一形状构造 core 子进程（serve + --data/--plugins/--listen/--gw-listen）。
//
// gwListen 只是让 core 在浏览器直连它自己的端口时能提示「请访问 gateway 端口」；
// core 拿不到它也能正常工作（退化为不做提示）。
func newCoreIPC(exe, data, plugins, coreAddr, gwListen string) *ipc.CoreIPC {
	// W3-58：core 与所有插件共用同一个数据根（= gateway 的 data 目录）——
	// 凭据/统计/日志集中在这里，插件拿到的 `--data` 也就是它。
	args := []string{"serve", "--data", data, "--plugins", plugins, "--listen", coreAddr}
	if gwListen != "" {
		args = append(args, "--gw-listen", gwListen)
	}
	return ipc.New(exe, args...)
}

// loadGWSection 给 CLI 分支用：读指定数据目录的 gateway 段（不建热更新存储）。
func loadGWSection(dataDir string) gatewayConfig {
	return loadGatewaySection(appconfig.OpenData(dataDir))
}

// distFor 组装分发配置（W3-48 v2）：优先级 CLI > 配置段 > 内置默认。
//
// CLI/env 不落盘（W3-35 同一口径），所以这里只算本次生效值。
func distFor(c gatewayConfig, registryRepo, registryRef string, proxies []string) gw.Dist {
	prx := append([]string{}, firstNonEmptyList(proxies, c.DownloadProxies, defaultProxies)...)
	return gw.Dist{
		Registry:    sourceOf(firstNonEmpty(registryRepo, c.RegistryRepo, defaultRegistryRepo), firstNonEmpty(registryRef, c.RegistryRef, defaultRegistryRef)),
		Proxies:     prx,
		ProtocolVer: protocolVersion,
		TTL:         time.Duration(c.IndexTTLMin) * time.Minute,
		Fetch: registry.Options{
			GitHubBase:   c.GitHubBase,
			CodeloadBase: c.CodeloadBase,
		},
		// 基址被改写时（离线夹具/mock 上游）它的主机也要进下载允许列表，否则定位出的 URL 会被 allow 过滤掉。
		ExtraHosts: hostOfList(c.GitHubBase, c.CodeloadBase),
	}
}

// sourceOf 把配置值解释成注册表来源：含 `://` 当绝对 tarball URL（离线夹具/mock 上游），
// 否则当 owner/repo（走 codeload tarball）。
func sourceOf(val, ref string) registry.Source {
	if strings.Contains(val, "://") {
		return registry.Source{URL: val, Name: "official"}
	}
	return registry.Source{Repo: val, Ref: ref, Name: "official"}
}

// hostOfList 取一组 URL 的主机名（给 Dist.ExtraHosts 用；空串与非法值跳过）。
func hostOfList(urls ...string) []string {
	var out []string
	for _, s := range urls {
		if u, err := url.Parse(strings.TrimSpace(s)); err == nil && u.Hostname() != "" {
			out = append(out, u.Hostname())
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstNonEmptyList(vals ...[]string) []string {
	for _, v := range vals {
		if len(v) > 0 {
			return v
		}
	}
	return nil
}

// absPath 转绝对路径（更新要拿它做 rename 目标，相对路径在子进程 cwd 下会指错地方）。
func absPath(p string) string {
	if p == "" {
		return ""
	}
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// selfExe 当前可执行文件绝对路径（仅用于「gateway 需手动升级」提示里写清要换哪个文件）。
func selfExe() string {
	if p, err := os.Executable(); err == nil {
		return absPath(p)
	}
	return absPath(os.Args[0])
}

// coreVersionIPC 经 IPC 取 core 版本（W3-62 定案 2：gateway↔core 内部对表走 IPC，不走 HTTP）。
func coreVersionIPC(ci *ipc.CoreIPC) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := ci.Invoke(ctx, "version.get", nil)
	if err != nil || len(res.Result) == 0 {
		return ""
	}
	var v struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(res.Result, &v) != nil {
		return ""
	}
	return v.Version
}

// corePluginsIPC 经 IPC 取 core 已发现插件（plugin_id → {version, slots}）；core 未就绪返回 nil。
func corePluginsIPC(ci *ipc.CoreIPC) map[string]gw.CorePlugin {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := ci.Invoke(ctx, "plugins.list", nil)
	if err != nil || len(res.Result) == 0 {
		return nil
	}
	var v struct {
		Plugins map[string]gw.CorePlugin `json:"plugins"`
	}
	if json.Unmarshal(res.Result, &v) != nil {
		return nil
	}
	return v.Plugins
}

func defaultDataDir() string {
	if d := os.Getenv("WW3_DATA"); d != "" {
		return d
	}
	exe, _ := os.Executable()
	return filepath.Join(filepath.Dir(exe), "data")
}

func defaultPluginsDir() string {
	if d := os.Getenv("WW3_PLUGINS"); d != "" {
		return d
	}
	exe, _ := os.Executable()
	return filepath.Join(filepath.Dir(exe), "plugins")
}

func defaultCoreExe() string {
	exe := "ww3-core"
	if strings.Contains(os.Getenv("OS"), "Windows_NT") {
		exe = "ww3-core.exe"
	}
	self, _ := os.Executable()
	cand := filepath.Join(filepath.Dir(self), exe)
	if _, err := os.Stat(cand); err == nil {
		return cand
	}
	if p, err := exec.LookPath(exe); err == nil {
		return p
	}
	return cand
}

func fail(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	l.Errorf("%s", msg)
	fmt.Fprintf(os.Stderr, "[gateway] %s\n", msg)
	os.Exit(1)
}

func fatal(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	l.Errorf("%s", msg)
	fmt.Fprintf(os.Stderr, "[gateway] %s\n", msg)
	os.Exit(1)
}

// ---- 托盘/平台小工具（避免在 main 里散落平台代码）----

// closeTray 是托盘 panic 后的收尾占位（目前只需确保图标不残留）。
func closeTray() { tray.Quit(2 * time.Second) }

// uiURL 把监听地址换成浏览器可访问的地址（0.0.0.0/* 时回退 127.0.0.1）。
func uiURL(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://" + listen + "/"
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/"
}

// openBrowser 用系统默认浏览器打开地址。
func openBrowser(u string) {
	cmd := exec.Command("cmd", "/c", "start", "", u)
	_ = cmd.Start()
}

// openPath 用系统默认程序打开文件/目录。
func openPath(p string) error {
	if p == "" {
		return fmt.Errorf("路径为空")
	}
	if _, err := os.Stat(p); err != nil {
		return err
	}
	return exec.Command("cmd", "/c", "start", "", p).Start()
}

// askYesNo 弹是/否框（Windows 走 MessageBox；其他平台退化为直接确认）。
func askYesNo(title, msg string) bool { return askYesNoImpl(title, msg) }

// traceLevel 解析生效的调试级别（W3-87：三级取代早先并存的 trace/debug 两个布尔）。
//
// 优先级：新字段 trace_level > 历史字段 trace/debug。历史字段只在这里读一次，
// 目的是让老配置文件不至于「设了 trace=true 却悄悄不生效」——那比报错更难受。
// 但**不写回**：用户下次在面板改级别时自然会被新字段覆盖，无需迁移代码。
func (c gatewayConfig) traceLevel() cli.TraceLevel {
	if c.TraceLevel != "" {
		if lvl, ok := cli.ParseTraceLevel(c.TraceLevel); ok {
			return lvl
		}
	}
	// 历史组合：debug（只提级别）与 trace（落报文），verbose 优先。
	if c.Trace {
		return cli.TraceVerbose
	}
	if c.Debug {
		return cli.TraceOn
	}
	return cli.TraceOff
}
