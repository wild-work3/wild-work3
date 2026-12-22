// Package webproc 管理插件 Web `serve` 进程（UI Slot 平台化）：
//
//   - 按需启动：首次命中 /ext/<id>/* 或宿主点标签时拉起，同一插件并发请求只 spawn 一个进程；
//   - 端口发现：读子进程 stdout 的单条 serve-ready 就绪帧，再探 /healthz 通过才对外发布；
//   - 路由保活：每次命中 /ext/<id>/* 更新最近访问时间，超过 TTL（缺省 10 分钟）无路由则回收；
//   - 生命周期：崩溃/卸载/更新前停止并等待退出（Windows 文件锁释放）。
//
// 这是 gateway 的职责（AGENTS §四）：gateway 是插件 serve 的唯一消费者，负责反代、端点
// 管理和插件管理；core 只管发现与对话/控制面一次性调用，不管插件的 Web 进程。
package webproc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"wild-work3/main/protocol/cli"
	"wild-work3/main/protocol/meta"
)

// DefaultTTL 是插件 serve 进程在无 /ext/<id>/* 路由后的空闲回收时间。
const DefaultTTL = 10 * time.Minute

// Plugin 一个已发现插件的 Web 启动快照（来自 core 的受限运行时快照）。
type Plugin struct {
	ID         string
	Version    string
	UI         *meta.UI
	HTTPRoutes []meta.HTTPRoute // 通用 HTTP 路由声明（W3-95）
	Exe        string           // 可执行文件绝对路径
	Args       []string         // entry.json 的 args 前缀（单 exe 插件为空）
	// Env 是 core 下发的额外环境变量（目前只有代理，W3-80）。
	// serve 进程拉上游（会话列表/历史）必须走与对话相同的出口，
	// 而它只拿到 --data/--listen，拿不到 core 的代理配置。
	Env map[string]string
}

// HasUI 报告是否声明了任意 UI slot。
func (p Plugin) HasUI() bool { return p.UI.HasAny() }

// HasServe 报告是否需要 gateway 按需拉起 serve（声明了 UI 或 HTTP 路由）。
func (p Plugin) HasServe() bool {
	return (p.UI != nil && p.UI.HasAny()) || len(p.HTTPRoutes) > 0
}

// State serve 进程状态。
type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateReady    State = "ready"
	StateFailed   State = "failed"
)

// Status 对外可见的进程状态（/gw/ui/status 返回）。
type Status struct {
	PluginID string `json:"plugin_id"`
	State    State  `json:"state"`
	Gen      int64  `json:"gen"`
	Port     int    `json:"port,omitempty"`
	Error    string `json:"error,omitempty"`
}

// entry 内部一条进程状态。
type entry struct {
	mu         sync.Mutex
	plugin     Plugin
	state      State
	gen        int64
	cmd        *exec.Cmd
	target     *url.URL
	lastAccess time.Time
	err        string
	starting   bool // 是否有在途的启动（并发去重）
	startDone  chan struct{}
}

// Manager 插件 Web 进程管理器。
type Manager struct {
	mu      sync.Mutex
	entries map[string]*entry
	dataDir string
	ttl     time.Duration
	log     *cli.Logger
	stop    chan struct{}
	done    chan struct{}
}

// New 创建管理器；dataDir 传给插件 serve 的 --data（共享数据根）。
func New(dataDir string, log *cli.Logger) *Manager {
	m := &Manager{
		entries: map[string]*entry{},
		dataDir: dataDir,
		ttl:     DefaultTTL,
		log:     log,
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
	go m.reapLoop()
	return m
}

// SetTTL 覆盖空闲回收时长（0 = 不回收，慎用）。
func (m *Manager) SetTTL(d time.Duration) {
	m.mu.Lock()
	if d > 0 {
		m.ttl = d
	}
	m.mu.Unlock()
}

// Sync 用 core 的最新发现快照替换插件表（core 重启/插件装卸后调用）。
//
// 不在快照里的插件（卸载、或不再声明 UI）必须**同时**从 entries 里摸掉：
// 只停进程不删条目，已消失的插件会继续占一个导航标签（uiLayoutHandler 遍历 Plugins()）。
// 停进程放在锁外走 goroutine：stopEntry 会等子进程真退出（Windows 要释放文件锁），
// 不能把 Sync 卡住——gateway 拉插件 Web 快照是周期性的。
func (m *Manager) Sync(plugins []Plugin) {
	byID := map[string]Plugin{}
	for _, p := range plugins {
		if p.HasServe() {
			byID[p.ID] = p
		}
	}
	m.mu.Lock()
	dying := make([]*entry, 0, 2)
	for id, e := range m.entries {
		if _, ok := byID[id]; !ok {
			dying = append(dying, e)
			delete(m.entries, id)
		}
	}
	for id, pl := range byID {
		cur, ok := m.entries[id]
		if !ok {
			m.entries[id] = &entry{plugin: pl, state: StateStopped, lastAccess: time.Now()}
			continue
		}
		cur.mu.Lock()
		sameExe := cur.plugin.Exe == pl.Exe
		if sameExe {
			cur.plugin = pl // 同二进制：只刷新版本/args/UI 声明
		}
		cur.mu.Unlock()
		if !sameExe { // 升级换了 exe → 旧进程停掉并摸掉旧条目，否则 Ensure 会复活旧二进制
			dying = append(dying, cur)
			m.entries[id] = &entry{plugin: pl, state: StateStopped, lastAccess: time.Now()}
		}
	}
	m.mu.Unlock()

	for _, e := range dying {
		go func(e *entry) { _ = m.stopEntry(e, 5*time.Second) }(e)
	}
}

// Target 返回某插件的反代目标（无则 nil）。命中即刷新 lastAccess（路由保活）。
func (m *Manager) Target(id string) *url.URL {
	m.mu.Lock()
	e := m.entries[id]
	m.mu.Unlock()
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state == StateReady && e.target != nil {
		e.lastAccess = time.Now()
		return e.target
	}
	return nil
}

// Ensure 按需启动插件 serve 并等待就绪。并发调用去重：同一插件只启动一次。
//
// 返回 (port, error)。启动超时 startTimeout 后返回错误并标记 failed。
func (m *Manager) Ensure(ctx context.Context, id string, startTimeout time.Duration) (int, error) {
	m.mu.Lock()
	e := m.entries[id]
	m.mu.Unlock()
	if e == nil {
		return 0, fmt.Errorf("插件未发现或未声明 UI: %s", id)
	}
	if startTimeout <= 0 {
		startTimeout = 10 * time.Second
	}

	for {
		e.mu.Lock()
		switch e.state {
		case StateReady:
			e.lastAccess = time.Now()
			port := portOf(e.target)
			e.mu.Unlock()
			return port, nil
		case StateStarting:
			done := e.startDone
			e.lastAccess = time.Now()
			e.mu.Unlock()
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-done:
				continue // 重新读状态（ready 或 failed）
			}
		default: // stopped / failed：发起启动
			e.starting = true
			e.startDone = make(chan struct{})
			e.state = StateStarting
			e.gen++
			e.err = ""
			e.lastAccess = time.Now()
			gen := e.gen
			pl := e.plugin
			e.mu.Unlock()
			go m.start(id, gen)
			// 发起后等待本轮完成
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-e.startDone:
				_ = pl
				continue
			}
		}
	}
}

// start 启动一次 serve 并等就绪；结束时关闭 startDone。
func (m *Manager) start(id string, gen int64) {
	e := m.entry(id)
	pl := m.pluginOf(e)

	cmd := exec.Command(pl.Exe, append(append([]string{}, pl.Args...), "serve", "--data", m.dataDir, "--listen", "127.0.0.1:0")...)
	cmd.Env = append(os.Environ(), "WW3_DATA="+m.dataDir)
	// core 下发的额外环境变量（代理）：插件面板拉上游要用同一个出口（W3-80）。
	// 用 MAP 遍历顺序不稳定，但不影响语义（都是独立键值）；保险起见按 key 排序。
	if len(pl.Env) > 0 {
		keys := make([]string, 0, len(pl.Env))
		for k := range pl.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			cmd.Env = append(cmd.Env, k+"="+pl.Env[k])
		}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		m.finishStart(id, gen, "", err)
		return
	}
	if m.log != nil {
		cmd.Stderr = m.logWriter("web:" + id)
	} else {
		cmd.Stderr = os.Stderr
	}
	if err := cmd.Start(); err != nil {
		m.finishStart(id, gen, "", err)
		return
	}
	e.mu.Lock()
	e.cmd = cmd
	e.mu.Unlock()

	// 读就绪帧（stdout 第一条 JSONL）；超时未就绪则失败。
	listen, err := readReady(stdout, 10*time.Second)
	// 就绪帧之后继续 drain stdout，防插件误写 stdout 把管道填满阻塞。
	go io.Copy(io.Discard, stdout)

	if err != nil {
		_ = cmd.Process.Kill()
		m.finishStart(id, gen, "", err)
		return
	}
	// 探活 /healthz 通过才对外发布端口
	u, err := url.Parse("http://" + listen)
	if err != nil || !probeHealth(u) {
		if err == nil {
			err = fmt.Errorf("/healthz 探活失败")
		}
		_ = cmd.Process.Kill()
		m.finishStart(id, gen, "", err)
		return
	}
	m.finishStart(id, gen, listen, nil)
	// 等进程退出（自然退出/被杀）；退出后若仍是当前代次则标记 stopped。
	_ = cmd.Wait()
	m.markExited(id, gen)
}

func (m *Manager) finishStart(id string, gen int64, listen string, err error) {
	e := m.entry(id)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gen != gen {
		return // 已被更新/停止取代
	}
	e.starting = false
	if err != nil {
		e.state = StateFailed
		e.err = err.Error()
	} else {
		e.state = StateReady
		e.target, _ = url.Parse("http://" + listen)
	}
	close(e.startDone)
}

func (m *Manager) markExited(id string, gen int64) {
	e := m.entry(id)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gen != gen {
		return
	}
	e.cmd = nil
	e.target = nil
	if e.state == StateReady {
		e.state = StateStopped // 自然退出（TTL 回收/崩溃）
	}
}

// Stop 停止插件 serve 并等待退出（卸载/更新前调用，等 Windows 句柄释放）。
func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	e := m.entries[id]
	m.mu.Unlock()
	if e == nil {
		return nil
	}
	return m.stopEntry(e, 5*time.Second)
}

func (m *Manager) stopEntry(e *entry, timeout time.Duration) error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	cmd := e.cmd
	e.state = StateStopped
	e.target = nil
	e.cmd = nil
	e.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	_ = cmd.Process.Kill()
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("等待 serve 进程退出超时")
	}
}

// Plugins 返回当前快照里的全部插件（按 ID 字典序，供宿主聚合 UI 布局）。
func (m *Manager) Plugins() []Plugin {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Plugin, 0, len(m.entries))
	for _, e := range m.entries {
		e.mu.Lock()
		out = append(out, e.plugin)
		e.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Status 返回某插件当前状态（宿主轮询用）。
func (m *Manager) Status(id string) Status {
	m.mu.Lock()
	e := m.entries[id]
	m.mu.Unlock()
	if e == nil {
		return Status{PluginID: id, State: StateStopped}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return Status{PluginID: id, State: e.state, Gen: e.gen, Port: portOf(e.target), Error: e.err}
}

// Shutdown 停止所有 serve 进程（gateway 停机时调用，防孤儿进程）。
func (m *Manager) Shutdown() {
	close(m.stop)
	m.mu.Lock()
	ids := make([]string, 0, len(m.entries))
	for id := range m.entries {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.Stop(id)
	}
}

// reapLoop 定期回收超过 TTL 无路由的 serve 进程。
func (m *Manager) reapLoop() {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			m.mu.Lock()
			ttl := m.ttl
			now := time.Now()
			var idle []string
			for id, e := range m.entries {
				e.mu.Lock()
				stale := e.state == StateReady && now.Sub(e.lastAccess) > ttl
				e.mu.Unlock()
				if stale {
					idle = append(idle, id)
				}
			}
			m.mu.Unlock()
			for _, id := range idle {
				m.entry(id).mu.Lock()
				pl := m.entry(id).plugin
				m.entry(id).mu.Unlock()
				_ = pl
				if m.log != nil {
					m.log.Infof("回收空闲插件 serve 进程: %s", id)
				}
				_ = m.Stop(id)
			}
		}
	}
}

func (m *Manager) entry(id string) *entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entries[id]
}

func (m *Manager) pluginOf(e *entry) Plugin {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.plugin
}

// logWriter 把插件 stderr 写入 gateway 日志（带来源前缀）。
func (m *Manager) logWriter(prefix string) io.Writer {
	if m.log == nil {
		return os.Stderr
	}
	return &lineWriter{prefix: prefix, log: m.log}
}

type lineWriter struct {
	prefix string
	log    *cli.Logger
	buf    strings.Builder
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.buf.Write(p)
	for {
		i := strings.IndexByte(w.buf.String(), '\n')
		if i < 0 {
			break
		}
		line := w.buf.String()[:i]
		rest := w.buf.String()[i+1:]
		w.buf.Reset()
		w.buf.WriteString(rest)
		w.log.RawFile("[" + w.prefix + "] " + line + "\n")
	}
	return len(p), nil
}

// readReady 从 stdout 读第一条 JSONL，期望 serve-ready 帧；返回 listen 地址。
func readReady(r io.Reader, timeout time.Duration) (string, error) {
	type res struct {
		listen string
		err    error
	}
	ch := make(chan res, 1)
	go func() {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		if !sc.Scan() {
			ch <- res{err: fmt.Errorf("未读到 serve-ready 就绪帧（stdout 关闭）")}
			return
		}
		line := sc.Bytes()
		var fr cli.ServeReady
		if err := json.Unmarshal(line, &fr); err != nil || fr.Op != cli.ServeReadyOp || fr.Listen == "" {
			ch <- res{err: fmt.Errorf("首帧不是合法 serve-ready：%s", string(line))}
			return
		}
		ch <- res{listen: fr.Listen}
	}()
	select {
	case r := <-ch:
		return r.listen, r.err
	case <-time.After(timeout):
		return "", fmt.Errorf("等待 serve-ready 超时")
	}
}

// probeHealth 探 /healthz（纯本地无副作用探针），通过才算就绪。
func probeHealth(u *url.URL) bool {
	c := &http.Client{Timeout: 2 * time.Second}
	u2 := *u
	u2.Path = "/healthz"
	resp, err := c.Get(u2.String())
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func portOf(u *url.URL) int {
	if u == nil {
		return 0
	}
	var n int
	fmt.Sscanf(u.Port(), "%d", &n)
	return n
}
