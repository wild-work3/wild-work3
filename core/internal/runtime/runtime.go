// Package runtime 统一运行时管理器：发现插件、按需一次性启动插件进程并调用（W3-20 定案）。
//
// 运行形态（AGENTS §2-T / W3-20）：
//   - 渠道插件：**无常驻**。每次调用 spawn 一个进程走 `call`，读完结果即回收。
//   - 拦截器插件：同样**无常驻**（W3-25 修正 W3-20 早期措辞）——一次对话请求为链上每层各
//     spawn 一个 `call` 进程，走双向流方法 `hook.stream` 服务整段流，请求结束即回收。
//     实测依据见 temp/hook_resident_eval.md：spawn ≈7ms，且在流水线下与渠道 worker 并行启动、
//     不在关键路径上；常驻反而要长期占 ~12MB/层并在并发下慢 1.15–1.22x。
//
// 为什么不做常驻渠道 daemon：控制面调用是低频离散的（查模型、刷 token、看余额），
// 常驻要额外维护空闲回收、健康检查、插件升级后的一致性，收益不抵复杂度。代价是每次调用
// 都要付进程启动成本，因此这里必须做两件事（不能假定目标机器 65ms 就能起一个进程）：
//  1. **并发上限**：同一插件的在途调用数受 `max_workers`（缺省 4）限制，超出排队；
//  2. **批量串行化 + 间隔**：批量场景（刷新全部模型、批量签到、批量刷新账号）用
//     `CallByPlugin`——**按插件分组，组内串行 + `BatchGap`(200ms)、组间并行**。
//     串行的目的只是“别给同一个上游瞬间打一堆请求”，不同渠道是不同供应商，
//     把它们排成一条队列只会让总耗时线性叠加。
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"wild-work3/main/protocol/chat"
	"wild-work3/main/protocol/cli"
	"wild-work3/main/protocol/jsonl"
	"wild-work3/main/protocol/meta"
	"wild-work3/main/protocol/plugin"
	"wild-work3/main/protocol/rpc"
)

// 调用节流参数（见包注释）。
const (
	// DefaultMaxWorkers 是插件未声明 max_workers 时的同插件并发上限。
	DefaultMaxWorkers = 4
	// BatchGap 是批量调用之间的最小间隔：给对端机器留出进程创建/回收的喘息时间。
	BatchGap = 200 * time.Millisecond
	// DefaultTimeout 是单次一次性调用的默认超时（控制面：models.list / accounts.* / credits.*）。
	DefaultTimeout = 30 * time.Second
	// ChatTimeout 是 chat.generate 的默认超时。对话是流式长请求，不能用控制面的 30s：
	// 真实上游首字慢时整段超过 30s 很常见（raccoon 实测 33.5s、26s，被 30s 卡成
	// context deadline exceeded）。与插件侧 `timeout` 配置默认值 300 保持一致。
	ChatTimeout = 300 * time.Second
	// ManifestTimeout 是启动时对插件跑一次 `manifest` 的超时上限（W3-58）。
	//
	// 正常情况下 manifest 只序列化内存结构，几十毫秒；但 Python/Node 插件要拉起解释器，
	// 且用户可能把 entry.json 指向一个卡死的命令——不能因此拖死 core 启动。
	ManifestTimeout = 10 * time.Second
	// DiscoverMaxConcurrent 是 Discover 阶段同时 spawn 插件进程取 manifest 的上限。
	// 串行 20 个进程冷启动实测 ~1s；并发 4 个降到 ~200ms，且避免 20 个进程一起
	// spawn 互相抢占（Windows 进程创建昂贵，W3-63 启动提速）。
	DiscoverMaxConcurrent = BackgroundConcurrency
)

// Plugin 一个已安装插件（启动命令行 + 内存里的运行时元数据）。
type Plugin struct {
	Met    meta.Manifest
	Exe    string   // 启动用的可执行文件/解释器绝对路径
	Args   []string // 透传给 exe 的前缀参数（entry.json 的 args；单 exe 插件为空）
	Dir    string
	Source string // official | community
}

// Manager 插件进程管理器。
type Manager struct {
	mu      sync.Mutex
	plugins map[string]*Plugin       // plugin_id -> plugin
	sem     map[string]chan struct{} // plugin_id -> 并发信号量（懒建）
	// bgGate 是**全局**的后台批处理并发闸门（W3-94）。所有 RunBatch 共享它——
	// 账号同步 / 统计暖机 / 模型预取同时开跑时，总进程数仍不超过 BackgroundConcurrency，
	// 否则三者各 4 并发叠加成 12，启动尖峰没有被真正削掉。
	bgGate  chan struct{}
	lastUse map[string]time.Time      // 分组键（渠道实例 ID）-> 上次调用时间（批量间隔用）
	cache   map[string]cachedMsg      // "plugin|method" -> 缓存结果（config.schema 等静态元数据）
	refresh map[string]*refreshFlight // core 内同一凭据的在途刷新
	workDir string
	dataDir string
	coreURL string      // core 内部回环 API 基址（注入插件环境变量 WW3_CORE_URL，W3-95）
	log     *cli.Logger // 可选：core 注入后拦截器链的告警写入 core.log
}

// SetCoreURL 设置 core 内部回环 API 基址（插件进程通过 WW3_CORE_URL 访问 /internal/*）。
func (m *Manager) SetCoreURL(u string) {
	m.mu.Lock()
	m.coreURL = u
	m.mu.Unlock()
}

// coreEnv 返回注入插件子进程的 core 回环地址（空则不下发）。
func (m *Manager) coreEnv() []string {
	m.mu.Lock()
	u := m.coreURL
	m.mu.Unlock()
	if u == "" {
		return nil
	}
	return []string{"WW3_CORE_URL=" + u}
}

// SetLogger 注入日志器（拦截器链的降级/失败告警需要落到 core.log）。
func (m *Manager) SetLogger(l *cli.Logger) { m.log = l }

// cachedMsg 是一条被缓存的方法结果。
type cachedMsg struct {
	msg jsonl.Msg
	at  time.Time
}

// New 创建管理器；pluginsDir 为插件安装根目录（W3-58：`<plugins>/<id>/`，裸 ID 无版本层），
// dataDir 为共享数据根（插件 `--data` 指向它；stat/logs/config.json 都在其下）。
func New(pluginsDir, dataDir string) *Manager {
	return &Manager{
		plugins: map[string]*Plugin{},
		sem:     map[string]chan struct{}{},
		bgGate:  make(chan struct{}, BackgroundConcurrency),
		lastUse: map[string]time.Time{},
		cache:   map[string]cachedMsg{},
		refresh: map[string]*refreshFlight{},
		workDir: pluginsDir,
		dataDir: dataDir,
	}
}

// Register 注册插件。
func (m *Manager) Register(p *Plugin) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.plugins[p.Met.ID] = p
}

// Plugin 取插件。
func (m *Manager) Plugin(id string) *Plugin {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.plugins[id]
}

// Plugins 列出已注册插件。
func (m *Manager) Plugins() []*Plugin {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Plugin, 0, len(m.plugins))
	for _, p := range m.plugins {
		out = append(out, p)
	}
	return out
}

// SubPlugins 已废除（W3-58）：插件不再有私有数据根，全部共用 `<安装根>/data`。
//
// PluginDataDir 返回交给插件的 `--data` 值。
//
// W3-58：集成运行时所有插件共用同一个数据根（= core 的 `--data`），
// 凭据/统计/日志靠文件名前缀区分归属；单插件独立运行时仍可用 `--data` 指向任意目录。
func (m *Manager) PluginDataDir(pluginID string) string {
	_ = pluginID // 参数保留：调用方语义仍是「这个插件的数据目录」，只是现在大家共用一个
	return m.dataDir
}

// NotFoundError 旧布局检测：明确报错而非静默兼容（W3-58 未正式发版，不做迁移）。
var (
	errLegacyLayout = fmt.Errorf("检测到旧布局（<id>/<ver>/ 或 <id>@<kind>/ 目录）：插件目录必须是裸 plugins/<id>/，请清理后重装")
	// versionDirRe 匹配旧布局里 `<ver>` 子目录（如 1.0.0）。
	versionDirRe = regexp.MustCompile(`^\d+\.\d+(\.\d+)?$`)
)

// Discover 扫描插件目录（W3-58）：每个插件一个裸 `plugins/<id>/` 目录，**没有版本层、没有 manifest.json**。
//
// 目录名即插件 ID（插槽制：无 channel/hook 分类，插件身份 = 它注册的能力）；入口来自
// `entry.json`（多文件/解释器插件）或目录内唯一的可执行文件（单二进制插件）。元数据靠对入口
// 跑一次 `manifest` 获得，**只放内存**（Plugin.Met），不落盘——文件缓存迟早会与 exe 漂移。
func (m *Manager) Discover() error {
	// 重新扫描意味着插件可能已升级，静态元数据缓存（config.schema）必须失效。
	m.ClearCache()
	ents, err := os.ReadDir(m.workDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	// 收集候选目录（先只读目录名与入口，不 spawn 进程），再用有界并发跑 manifest。
	// 串行 spawn 20 个进程冷启动实测 ~1s；并发 4 个降到 ~200ms（W3-63 启动提速）。
	type cand struct {
		id, dir string
		cmd     Entry
	}
	var cands []cand
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		// 安装半成品与升级备份不参选（都是我们自己按规则生成的）
		if strings.HasPrefix(name, ".") || strings.HasSuffix(strings.ToLower(name), ".bak.zip") {
			continue
		}
		// 旧布局（<id>/<ver>/ 或 <id>@<kind>/ 目录）残留：明确报可读原因，不静默兼容（W3-58 未发版）
		if strings.Contains(name, "@") || looksLegacyPluginDir(filepath.Join(m.workDir, name)) {
			m.logf("%s: %v", name, errLegacyLayout) // 必须进 core.log：只写 stderr 的话现场只能看到「/core/plugins 为空」
			continue
		}
		dir := filepath.Join(m.workDir, name)
		cmd, cerr := EntryOf(dir)
		if cerr != nil {
			m.logf("%s: %v", name, cerr)
			continue
		}
		cands = append(cands, cand{id: name, dir: dir, cmd: cmd})
	}

	// 有界并发跑 manifest：最多 DiscoverMaxConcurrent（4）个插件进程同时在跑，
	// 避免冷启动时 20 个进程一起 spawn 互相抢占（Windows 进程创建昂贵）。
	sem := make(chan struct{}, DiscoverMaxConcurrent)
	type result struct {
		c   cand
		man meta.Manifest
		err error
	}
	resCh := make(chan result, len(cands))
	var wg sync.WaitGroup
	for _, c := range cands {
		wg.Add(1)
		go func(c cand) {
			defer wg.Done()
			sem <- struct{}{} // 获取并发配额
			defer func() { <-sem }()
			man, err := m.readManifest(c.dir, c.cmd)
			resCh <- result{c: c, man: man, err: err}
		}(c)
	}
	wg.Wait()
	close(resCh)

	// 按目录序（ReadDir 返回的字典序）消费结果，保证注册顺序稳定、日志顺序可读。
	byDir := make(map[string]result, len(cands))
	for r := range resCh {
		byDir[r.c.dir] = r
	}
	for _, c := range cands {
		r := byDir[c.dir]
		if r.err != nil {
			m.logf("%s: 取 manifest 失败: %v", c.id, r.err)
			continue
		}
		// 目录名与自报身份必须一致，否则就是装错了/残留了别的版本
		if r.man.ID != c.id {
			m.logf("%s: 入口自报 id=%q，与目录名不符", c.id, r.man.ID)
			continue
		}
		m.Register(&Plugin{Met: r.man, Exe: c.cmd.Exe, Args: c.cmd.Args, Dir: c.dir, Source: "official"})
	}
	// 预热 config.schema 缓存（W3-76）。
	//
	// 面板的 /core/state 与 /core/plugins 都要给每个插件附 config.schema（「添加渠道」向导用），
	// 而 CachedCall 只在**成功**后才写缓存：冷启动首访就是「串行 spawn 19 个进程」
	// （实测 443ms，Windows 每次 CreateProcess≈21ms）。放在这里做，是因为发现阶段本来就
	// 已经在 spawn 进程，再加一轮不改变启动量级，却能把面板首屏从 400ms+ 降到毫秒级。
	//
	// 仍然传 ctx 超时：某个插件卡住只让它的 schema 缺省（前端退化为「无字段」），
	// 绝不阻塞 core 就绪——面板可用性优先于表单完整度。
	m.prewarmSchemas()
	return nil
}

// prewarmSchemas 并发预热各插件的 config.schema 缓存（有界并发，避免进程风暴）。
func (m *Manager) prewarmSchemas() {
	plugins := m.Plugins()
	var wg sync.WaitGroup
	sem := make(chan struct{}, DiscoverMaxConcurrent)
	for _, p := range plugins {
		if !p.Met.Capabilities.HasControl("config.schema") {
			continue // 未声明就不问，省一次进程
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := m.CachedCall(ctx, id, "config.schema", nil); err != nil {
				m.logf("%s: 预热 config.schema 失败: %v", id, err)
			}
		}(p.Met.ID)
	}
	wg.Wait()
}

// looksLegacyPluginDir 判断目录是否旧布局（<id>/<ver>/ 多版本结构）残留。
// 只靠结构特征（有 current 或版本号子目录），不靠目录名猜，避免误删用户自建的目录。
func looksLegacyPluginDir(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "current")); err == nil {
		return true
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		if e.IsDir() && versionDirRe.MatchString(e.Name()) {
			return true
		}
	}
	return false
}

// ManifestSnapshot 聚合所有插件 manifest 的磁盘缓存（<data>/manifests.json，派生快照）。
//
// 只用于展示/服务（agent-hook 注入、gateway 对表），**运行时事实仍是内存里的 Plugin.Met**（W3-58
// 「manifest 只放内存」）；本文件在 Discover / 安装 / 卸载 / 升级后重建，绝不反向作为运行依据。
type ManifestSnapshot struct {
	Version     int                      `json:"version"`
	GeneratedAt string                   `json:"generated_at"` // RFC3339
	Plugins     map[string]meta.Manifest `json:"plugins"`      // plugin_id -> manifest
}

const manifestSnapshotVersion = 1

// ManifestSnapshotPath 磁盘缓存路径。
func (m *Manager) ManifestSnapshotPath() string { return filepath.Join(m.dataDir, "manifests.json") }

// WriteManifestSnapshot 把内存里已注册的 manifest 聚合成快照写盘（tmp+rename）。
func (m *Manager) WriteManifestSnapshot() error {
	m.mu.Lock()
	snap := ManifestSnapshot{
		Version:     manifestSnapshotVersion,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Plugins:     make(map[string]meta.Manifest, len(m.plugins)),
	}
	for id, p := range m.plugins {
		snap.Plugins[id] = p.Met
	}
	m.mu.Unlock()
	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	path := m.ManifestSnapshotPath()
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadManifestSnapshot 读磁盘快照（文件缺失/坏 JSON 返回 nil；调用方自行降级）。
func ReadManifestSnapshot(path string) *ManifestSnapshot {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var snap ManifestSnapshot
	if err := json.Unmarshal(b, &snap); err != nil || snap.Version != manifestSnapshotVersion {
		return nil
	}
	return &snap
}

// entryFile 是多文件插件声明启动命令行的固定文件名（单二进制插件不需要它）。
type entryFile struct {
	Exe  string   `json:"exe"`  // 可执行文件/解释器路径（相对插件目录或绝对路径）
	Args []string `json:"args"` // 透传给 exe 的前缀参数（如 ["app/main.py"]）
}

// Entry 一个插件目录的启动命令行（Exe + Args，后续由调用方追加子命令与 --data）。
type Entry struct {
	Exe  string
	Args []string
}

// EntryOf 解析插件目录的启动方式（W3-58）：
//
//   - 有 `entry.json` → 用它的 exe/args（相对路径按插件目录解析，绝对路径原样用）；
//   - 没有 → 目录里必须**恰好一个**可执行文件（`.tmp*`/`*.bak.zip`/`entry.json` 不参选）。
//
// 刻意不做“多候选猜一个”的降级：宁可报「入口不明确」也不执行一个碰巧像程序的帮助文件。
func EntryOf(dir string) (Entry, error) {
	b, err := os.ReadFile(filepath.Join(dir, "entry.json"))
	if err == nil {
		var ef entryFile
		if err := json.Unmarshal(b, &ef); err != nil {
			return Entry{}, fmt.Errorf("entry.json 解析失败: %w", err)
		}
		if strings.TrimSpace(ef.Exe) == "" {
			return Entry{}, fmt.Errorf("entry.json 缺 exe 字段")
		}
		exe := ef.Exe
		if !filepath.IsAbs(exe) {
			exe = filepath.Join(dir, filepath.FromSlash(exe))
		}
		return Entry{Exe: exe, Args: ef.Args}, nil
	}
	if !os.IsNotExist(err) {
		return Entry{}, fmt.Errorf("读 entry.json 失败: %w", err)
	}
	cands, err := exeCandidates(dir)
	if err != nil {
		return Entry{}, err
	}
	switch len(cands) {
	case 0:
		return Entry{}, fmt.Errorf("目录内没有可执行文件，也没有 entry.json")
	case 1:
		return Entry{Exe: filepath.Join(dir, cands[0])}, nil
	default:
		return Entry{}, fmt.Errorf("入口不明确（找到 %d 个可执行文件 %v），多文件插件必须提供 entry.json", len(cands), cands)
	}
}

// exeCandidates 列出插件目录根下的入口候选（忽略升级备份与安装半成品）。
//
// 判定不能靠扩展名：发布资产名是 `<id>-<ver>-<os>-<arch>`（如 kilo-1.0.1-linux-amd64），
// filepath.Ext 会把它拆成 `.1-linux-amd64`，任何白名单都会被真实文件名绕过。故按文件头嗅探。
func exeCandidates(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if isExecutable(filepath.Join(dir, e.Name())) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// readManifest 对入口跑一次 `manifest` 并把结果留在内存（W3-58：安装树里不再有 manifest.json）。
//
// 加短超时与输出上限：插件卡死或疯狂输出不能拖垮 core 启动；失败即跳过该插件并报可读原因。
func (m *Manager) readManifest(dir string, cmd Entry) (meta.Manifest, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ManifestTimeout)
	defer cancel()
	args := append(append([]string{}, cmd.Args...), "manifest")
	c := exec.CommandContext(ctx, cmd.Exe, args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "WW3_DATA="+m.dataDir)
	out, err := c.Output()
	if err != nil {
		return meta.Manifest{}, fmt.Errorf("执行 %s manifest 失败: %w", filepath.Base(cmd.Exe), err)
	}
	var man meta.Manifest
	if err := json.Unmarshal(out, &man); err != nil {
		return meta.Manifest{}, fmt.Errorf("manifest 输出不是合法 JSON（前 200 字节: %s）: %w", head(out, 200), err)
	}
	if man.ID == "" {
		return meta.Manifest{}, fmt.Errorf("manifest 缺 id")
	}
	return man, nil
}

// head 取前 n 字节用于报错（避免把整份输出贴进日志）。
func head(b []byte, n int) string {
	if len(b) > n {
		b = b[:n]
	}
	return string(b)
}

// isExecutable 判定是否可当作入口。
//
// 两道判据（任一命中即可，**不依赖交付物词干**）：
//
//	① 文件头是可执行体魔数：PE(MZ)/ELF/Mach-O/shebang；
//	② 扩展名是 shell 脚本（.bat/.cmd/.sh）——脚本正文是文本，无法按魔数识别，只能认扩展名。
//
// 这样 `kilo-1.0.1-linux-amd64` 这种带点但实为 ELF 的发布资产能被正确识别，
// 而 .json/.md/LICENSE 这类纯文本两头都不命中（无需维护黑名单）。
func isExecutable(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".bat", ".cmd", ".sh":
		return true
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [4]byte
	if _, err := io.ReadFull(f, b[:]); err != nil {
		return false
	}
	if b[0] == 'M' && b[1] == 'Z' { // PE/COFF
		return true
	}
	if b[0] == 0x7F && b[1] == 'E' && b[2] == 'L' && b[3] == 'F' { // ELF
		return true
	}
	if b[0] == '#' && b[1] == '!' { // Unix shebang（无扩展名脚本）
		return true
	}
	switch b { // Mach-O（小端/大端、32/64 位、fat）
	case [4]byte{0xFE, 0xED, 0xFA, 0xCE}, [4]byte{0xFE, 0xED, 0xFA, 0xCF},
		[4]byte{0xCE, 0xFA, 0xED, 0xFE}, [4]byte{0xCF, 0xFA, 0xED, 0xFE},
		[4]byte{0xCA, 0xFE, 0xBA, 0xBE}:
		return true
	}
	return false
}

// semOf 取（懒建）某插件的并发信号量，容量来自 manifest 的 max_workers。
func (m *Manager) semOf(pluginID string, maxWorkers int) chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sem[pluginID]; ok {
		return s
	}
	if maxWorkers <= 0 {
		maxWorkers = DefaultMaxWorkers
	}
	s := make(chan struct{}, maxWorkers)
	m.sem[pluginID] = s
	return s
}

// acquire 取得一次调用配额；ctx 取消时返回错误（排队中的调用可被取消）。
func (m *Manager) acquire(ctx context.Context, pluginID string, maxWorkers int) error {
	select {
	case m.semOf(pluginID, maxWorkers) <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) release(pluginID string) {
	m.mu.Lock()
	s := m.sem[pluginID]
	m.mu.Unlock()
	if s != nil {
		<-s
	}
}

// Call 调一次渠道插件方法（一次性进程，W3-20）。
//
// params 可以是任意可 JSON 序列化值，约定控制面方法至少带 {"config": ...}。
// 返回插件写回的 result 帧；err 为传输层/RPC 层错误（插件业务错误在 msg.Error 里）。
func (m *Manager) Call(ctx context.Context, pluginID, method string, params any) (jsonl.Msg, error) {
	return m.controlCall(ctx, "", pluginID, method, params)
}

// CallGroup 带并发分组键的一次调用（group 应为**渠道实例 ID**）。
//
// 与 Call 的唯一区别是「距上次调用的间隔」（gapBefore）按 group 而非 pluginID 计时：
// 同一插件的不同区域实例（q-cn / q-com、wb-cn / wb-global）连的是不同上游，
// 不该互相等 200ms。并发配额（max_workers）仍按 pluginID 算。
func (m *Manager) CallGroup(ctx context.Context, group, pluginID, method string, params any) (jsonl.Msg, error) {
	return m.controlCall(ctx, group, pluginID, method, params)
}

// call 是调用实现。group 是「同一上游」标识（渠道实例 ID），留空时退化为 pluginID。
// 两个维度不同：**并发配额按 pluginID**（受限的是进程数，同一插件的不同区域实例共用同一个 exe），
// **间隔计时按 group**（受限的对象是单个上游）。
// isConversationMethod 报告该方法是否属于**会话面**（对话），因而豁免进程池与批量间隔。
//
// 会话面目前只有 `chat.generate`（IPC_CHAT.md 定案的唯一流式方法）。
// 新增会话面方法时必须同步加到这里——否则新方法会意外受后台队列节流。
func isConversationMethod(method string) bool {
	return method == "chat.generate"
}

func (m *Manager) call(ctx context.Context, group, pluginID, method string, params any, cb *rpc.Callback) (jsonl.Msg, error) {
	m.mu.Lock()
	p, ok := m.plugins[pluginID]
	m.mu.Unlock()
	if !ok {
		return jsonl.Msg{}, fmt.Errorf("插件未安装: %s", pluginID)
	}
	if group == "" {
		group = pluginID
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		// 对话与控制面的超时量级差一个数量级，不能共用同一个默认值。
		t := DefaultTimeout
		if method == "chat.generate" {
			t = ChatTimeout
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t)
		defer cancel()
	}
	// 进程池只管**后台批量建缓存**的控制面调用（W3-94 用户定案）。
	//
	// 括号里的话是这条判据的全部理由：一请求一进程（W3-20）已让每次对话多一次 spawn，
	// 若再让它排在后台预取/统计暖机后面等配额，首字延迟会被无关任务拖慢。
	// 因此 `chat.generate` **永远不走进程池**、也不受批量间隔约束——发起即 spawn。
	//
	// 代价：会话面并发不受 max_workers 限制，极端情况下（用户狂点）可能瞬间起很多进程。
	// 这是用户明确接受的取舍——对话的实时性优先于后台任务的资源平滑。
	if !isConversationMethod(method) {
		if err := m.acquire(ctx, pluginID, p.Met.Execution.MaxWorkers); err != nil {
			return jsonl.Msg{}, err
		}
		defer m.release(pluginID)

		// 批量场景的间隔由 CallByPlugin/CallSerial 负责；这里只在「上一次调用刚结束」时补足间隔，
		// 避免上层密集循环（如面板一次渲染几十个渠道）瞬间拉起一串进程。
		m.gapBefore(ctx, group)
		defer m.markUsed(group)
	}

	return plugin.RunOnce(ctx, plugin.Spec{
		Exe: p.Exe,
		// 命令是裸名（W3-21）：<exe> call --data <插件根目录>。
		// --data 必须显式传：插件据此定位 <data>/{auths,logs,stat}；
		// 不传则退回 exe 目录，而 exe 在版本目录里，升级一次凭据就“消失”。
		// Args 前缀来自 entry.json（多文件/解释器插件），后面才是子命令与 --data。
		Args: append(append([]string{}, p.Args...), plugin.ModeCall, "--data", m.PluginDataDir(pluginID)),
		Env:  append(append([]string{"WW3_DATA=" + m.PluginDataDir(pluginID)}, debugEnv()...), m.coreEnv()...),
	}, method, params, cb)
}

// debugEnv 把统一调试级别显式传给插件子进程（W3-59 → W3-87 三级化）。
//
// 环境变量本来就会被 exec 继承，但显式再塞一次成本为零，且不受调用方自定义
// Env 覆盖的影响——调试级别是契约级开关，要求一次开启、全链生效。
// 只传一个变量（WW3_TRACE=off|on|verbose）：早期的 WW3_DEBUG 已弃用，
// 传两个布尔会出现父 off / 子 on 这类无法解释的状态。
func debugEnv() []string {
	if lvl := cli.TraceLevelOf(); lvl != cli.TraceOff {
		return []string{"WW3_TRACE=" + lvl.String()}
	}
	return nil
}

// gapBefore 若距上次调用不足 BatchGap 则等待（可被 ctx 取消）。key 是分组键（渠道实例 ID）。
func (m *Manager) gapBefore(ctx context.Context, key string) {
	m.mu.Lock()
	last, ok := m.lastUse[key]
	m.mu.Unlock()
	if !ok {
		return
	}
	if d := BatchGap - time.Since(last); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
		}
	}
}

func (m *Manager) markUsed(key string) {
	m.mu.Lock()
	m.lastUse[key] = time.Now()
	m.mu.Unlock()
}

// CallSerial 逐条执行一批调用，两条之间留 BatchGap（批量刷新模型/签到/账号等场景专用）。
//
// 与 Call 的区别：**串行**而不是受并发上限约束——批量任务本身就是「宁可慢一点，
// 也不要把目标机器打成一堆同时创建的进程」。单条失败不中断，errors 按输入顺序返回
// （成功的为 nil），调用方自己汇总。
//
// 注意：跨插件场景应改用 CallByPlugin——不同渠道是不同上游，串行没有意义。
func (m *Manager) CallSerial(ctx context.Context, jobs []Job) ([]jsonl.Msg, []error) {
	out := make([]jsonl.Msg, len(jobs))
	errs := make([]error, len(jobs))
	for i, j := range jobs {
		if ctx.Err() != nil {
			errs[i] = ctx.Err()
			continue
		}
		if i > 0 {
			select {
			case <-time.After(BatchGap):
			case <-ctx.Done():
				errs[i] = ctx.Err()
				continue
			}
		}
		out[i], errs[i] = m.Call(ctx, j.PluginID, j.Method, j.Params)
	}
	return out, errs
}

// CallByPlugin 按「调用分组」并发执行一批调用：**组间并发、组内串行 + BatchGap**。
//
// 分组键是 Job.Group（缺省回退到 PluginID）。**调用方应该传渠道实例 ID 而不是插件 ID**：
// 同一个插件可以承载多个上游互不相干的实例（qoder 插件的 q-cn 走 openapi.qoder.com.cn、
// q-com 走 openapi.qoder.sh；workbuddy 插件的 wb-cn 与 wb-global 也是两套独立配额），
// 按插件 ID 归组会把它们又串起来，白白叠加耗时。
//
// 真正的约束是「同一个上游别瞬间打一堆请求」，因此：
//   - 组内（同一上游）串行 + BatchGap；
//   - 组间（不同上游）并发；
//   - 同一插件的总进程数仍由 max_workers 信号量在 Manager.call 里把守。
//
// 结果与错误按输入顺序返回；组内某条失败不影响同组后续与其它组。
func (m *Manager) CallByPlugin(ctx context.Context, jobs []Job) ([]jsonl.Msg, []error) {
	out := make([]jsonl.Msg, len(jobs))
	errs := make([]error, len(jobs))
	// 按分组键归组，保留原始下标以便回填结果
	groups := make(map[string][]int, len(jobs))
	order := make([]string, 0, len(jobs))
	for i, j := range jobs {
		key := j.Group
		if key == "" {
			key = j.PluginID
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], i)
	}
	var wg sync.WaitGroup
	for _, key := range order {
		idxs := groups[key]
		wg.Add(1)
		go func(idxs []int) {
			defer wg.Done()
			for k, i := range idxs {
				if ctx.Err() != nil {
					errs[i] = ctx.Err()
					continue
				}
				if k > 0 { // 组内相邻两条之间留间隔
					select {
					case <-time.After(BatchGap):
					case <-ctx.Done():
						errs[i] = ctx.Err()
						continue
					}
				}
				out[i], errs[i] = m.controlCall(ctx, jobs[i].Group, jobs[i].PluginID, jobs[i].Method, jobs[i].Params)
			}
		}(idxs)
	}
	wg.Wait()
	return out, errs
}

// Job 是批量调用的一条。
//
// Group 是并发分组的键（**应填渠道实例 ID**）——同组串行、异组并发；
// 留空则按 PluginID 归组（此时同一插件的多实例会被串行，仅适合单实例插件）。
type Job struct {
	PluginID string
	Group    string
	Method   string
	Params   any
}

// SchemaTTL 是 config.schema 的缓存时长。
//
// config.schema 与插件版本绑定（插件升级后 runtime.Discover 重建缓存），可以长缓存；
// 面板每渲染一次渠道列表都去 spawn 一个进程问 schema 是纯浪费（W3-20 要避免的进程风暴）。
const SchemaTTL = 10 * time.Minute

// CachedCall 带 TTL 缓存的调用（目前只用于 config.schema 这类幂等元数据方法）。
//
// 缓存键 = 插件 ID + 方法；插件列表变更（升级/卸载）时调用方通过 ClearCache 清理。
func (m *Manager) CachedCall(ctx context.Context, pluginID, method string, params any) (jsonl.Msg, error) {
	key := pluginID + "|" + method
	m.mu.Lock()
	if c, ok := m.cache[key]; ok && time.Since(c.at) < SchemaTTL {
		msg := c.msg
		m.mu.Unlock()
		return msg, nil
	}
	m.mu.Unlock()

	msg, err := m.Call(ctx, pluginID, method, params)
	if err != nil {
		return msg, err
	}
	m.mu.Lock()
	m.cache[key] = cachedMsg{msg: msg, at: time.Now()}
	m.mu.Unlock()
	return msg, nil
}

// ClearCache 清空调用缓存（插件升级/卸载/重发现后调用）。
func (m *Manager) ClearCache() {
	m.mu.Lock()
	m.cache = map[string]cachedMsg{}
	m.mu.Unlock()
}

// ChatOptions 一次对话调用的选项。
type ChatOptions struct {
	PluginID string
	// ChannelID 是渠道实例 ID（q-cn / q-com 这类）。只用作并发分组键（gapBefore 间隔计时），
	// 不参与插件寻址；留空时退化为 PluginID。
	ChannelID      string
	ConversationID string
	OnEvent        func(name string, data json.RawMessage) error
	// Hooks 是本次请求要经过的拦截器链（W3-25）：按数组顺序执行，事件从链尾注入、
	// 反向穿过链后写入 OnEvent。为空则直通（零额外开销）。
	Hooks []HookSpec
}

// ChatStream 一次性进程执行一次 chat.generate，逐事件回调（W3-03 一请求一进程）。
//
// 返回 usage 与错误；正常结束时 err 为 nil。进程在 result 到达后立即回收，
// 不维护 conversation_id ↔ 进程映射（W3-11）。
//
// 配置了拦截器链时（opts.Hooks 非空），渠道事件经一个小缓冲 queue **边到边**穿过链：
// RunHooks 与渠道 worker 并行启动，事件反向穿过链尾→链头后写 OnEvent（见 hook.go 包注释）。
// core 绝不缓存整段响应（AGENTS §2-E / §9 红线），因此 OnEvent 收到的是链处理之后的
// **实时**事件；链上某层命中并返回错误时，本方法返回该错误（调用方应把它作为终止事件发给
// 下游，不补 [DONE]），同时渠道 worker 被提前终止——上游不再白跑完整段生成。
func (m *Manager) ChatStream(ctx context.Context, req *chat.GenerateRequest, opts ChatOptions) (*chat.Usage, error) {
	m.mu.Lock()
	_, ok := m.plugins[opts.PluginID]
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("插件未安装: %s", opts.PluginID)
	}
	// 对话不设额外超时：由 HTTP 客户端断连（ctx 取消）与插件侧 idle 看门狗共同决定生命周期。
	// 并发配额由 m.call 内部统一 acquire/release（同一插件信号量），此处**不得重复 acquire**——
	// 否则同一请求会占用两个配额，并发一旦超过 max_workers 就会互相饿死（实测 conc 6 时 30s 超时）。

	// 有拦截器时：hook 链与渠道 worker **并行**启动，事件边到边穿链（真流水线）。
	//	queue 只是抹平抖动的小缓冲，不是收集桶——消费者从第一帧起就在抽，因此既不会把
	//	首字延迟拖成整段生成时长，也不会因桶满而把反压一路堵回上游（旧实现两者都中）。
	//	无拦截器时 sink 直接就是 OnEvent（不多一次跳转）。
	useHooks := len(opts.Hooks) > 0

	// ── request.prepare 阶段：在 RunHooks（响应流水线）与渠道调用之前，
	// 串行执行声明了 request.prepare 能力的 hook，改写请求或 fail-closed 拒绝。──
	// 时序是硬约束：hook.stream 的 spawn 发生在 RunHooks 内部、且它会把 params.request
	// 序列化发给 hook 进程；prepare 必须在此之前完成，否则 hook.stream 看到的可能是改写前的请求。
	// prepare 失败 = 拒绝请求，渠道 worker 不启动（fail-closed，见 PrepareHooks）。
	if useHooks {
		if err := m.PrepareHooks(ctx, opts.Hooks, req); err != nil {
			return nil, err
		}
	}

	var (
		queue   chan HookEvent
		up      *HookUpstream // 上游结果摘要：spawn 时未知，故不随 params 下发，只在 upstream.end 帧里给
		stop    chan struct{} // 链提前退出时唤醒仍阻塞在 queue<- 的 sender
		sendWG  sync.WaitGroup
		hookErr chan error
	)
	emit := opts.OnEvent
	if useHooks {
		queue = make(chan HookEvent, 256)
		up = &HookUpstream{}
		stop = make(chan struct{})
		hookErr = make(chan error, 1)
		emit = func(name string, data json.RawMessage) error {
			sendWG.Add(1)
			defer sendWG.Done()
			select {
			case queue <- HookEvent{Name: name, Data: data}:
				return nil
			case <-stop:
				return errHookGone // 链已收尾/已报错退出：让 rpc readLoop 立刻脱身，别堵死上游
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		// 下游最终落笔：直接写 OnEvent。hook 的产出已经在 RunHooks 内部按层路由。
		//	stop 由本 goroutine 退出时关（而不是等渠道跑完）：链上任意一层报错就会立即从
		//	RunHooks 返回，此时 queue 再没人抽，必须马上把仍阻塞在 queue<- 的 sender 踢醒——
		//	否则渠道 worker 会把 256 帧缓冲写满后堵在 stdout 管道上，直到 ChatTimeout 才醒。
		go func() {
			defer close(stop)
			hookErr <- m.RunHooks(ctx, opts.Hooks, req, up, queue, opts.OnEvent)
		}()
	}

	var usage *chat.Usage
	var chanErr *streamErr // 渠道层错误（区别于拦截器层错误）
	cb := &rpc.Callback{OnEvent: func(msg *jsonl.Msg) error {
		var fields map[string]any
		if len(msg.Data) > 0 {
			_ = json.Unmarshal(msg.Data, &fields)
		}
		if msg.Event == "usage" && fields != nil {
			chat.MergeUsage(&usage, fields) // usage 可多帧更新；按字段合并，明确 0 仍视为上游实报
		}
		if msg.Event == "error" && fields != nil {
			msgText, _ := fields["message"].(string)
			kind, _ := fields["kind"].(string)
			chanErr = &streamErr{kind: kind, msg: msgText}
			if emit != nil {
				_ = emit(msg.Event, msg.Data)
			}
			return chanErr
		}
		if emit != nil {
			return emit(msg.Event, msg.Data)
		}
		return nil
	}}

	if req.ConversationID == "" {
		req.ConversationID = opts.ConversationID
	}

	_, callErr := m.call(ctx, opts.ChannelID, opts.PluginID, "chat.generate", req, cb)

	// 渠道流已结束（或失败）——填摘要、封队列，让链注入 upstream.end 并逐层收尾。
	if useHooks {
		// 摘要必须在 close(queue) 之前写完：RunHooks 是在 `for e := range src` 退出之后才读它，
		// 而「close 先于 range 结束」构成 happens-before（Go 内存模型），故无需额外加锁。
		up.OK = callErr == nil && chanErr == nil
		if chanErr != nil {
			up.Kind, up.Message = chanErr.kind, chanErr.msg
		}
		// 顺序不可换：先等所有 sender 真的离开（stop 已由链退出时关闭，不会有人再阻塞），
		// 最后才 close(queue)——否则就是 send on closed channel 打崩 core。
		sendWG.Wait()
		close(queue)
		if err := <-hookErr; err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return usage, ctxErr // 取消/超时是真因：链上的“拒绝事件”只是它的后果，别让 route 误判成拦截器故障
			}
			return usage, err // 拦截器层错误优先于渠道层：它才是下游该看到的终止原因
		}
	}

	if callErr != nil {
		// 插件以 ok=false 的 result 收尾时，错误在 result 里而不是传输层：
		// 统一转成带 kind 的 streamErr，让 route 能按 errkind 决定换号/冷却。
		var re *rpc.RPCError
		if errors.As(callErr, &re) {
			return usage, &streamErr{kind: re.Kind, msg: re.Message}
		}
		return usage, callErr
	}
	return usage, nil
}

func (m *Manager) callResultErr(msg jsonl.Msg) error {
	if msg.Error == nil {
		return nil
	}
	return &streamErr{kind: msg.Error.Kind, msg: msg.Error.Message}
}

type streamErr struct{ kind, msg string }

// errHookGone 表示拦截器链已不再消费事件（正常收尾或已报错退出）。
//
// why：链一旦退出，queue 就没人抽了，而渠道 worker 可能还在往下吐帧。emit 必须立刻返回错误
// 让 rpc readLoop 脱身（Invoke 随之返回 → 插件进程被回收 → 上游不再白跑），
// 否则就是“hook 已报错、渠道还在 streaming”的无限阻塞。它只是一个内部信号：
// ChatStream 总优先返回 hookErr（真正的终止原因），本错误不会冒到路由层。
var errHookGone = errors.New("拦截器链已退出")

func (e *streamErr) Error() string { return e.msg }

// Kind 返回错误分类（供 rpc.KindOf 提取）。
func (e *streamErr) Kind() string { return e.kind }

// NopCloser 便于把 bytes.Buffer 当作 io.WriteCloser。
type NopCloser struct{ io.Writer }

// Close 实现 io.Closer。
func (NopCloser) Close() error { return nil }

// ---- 统一的后台批处理（W3-94）----
//
// 背景：core 里有四处「批量拉起插件进程建缓存」的需求——启动发现（manifest）、
// config.schema 预热、账号同步（accounts.list）、以及统计/模型明细的暖机。
// 它们此前各写一套 `make(chan struct{}, N)` 或裸 wg，参数散落、行为不一致
// （有的限 4、有的不限、有的带 BatchGap）。
//
// 统一后的语义（与用户定案对齐：「进程池只适用于启动时并发调用多个插件获取数据并建立缓存」）：
//   - **只服务后台批量控制面调用**；对话（chat.generate）永不走这里，见 isConversationMethod。
//   - 并发上限是**全局**的（BackgroundConcurrency），不是每插件一份——
//     目的是削掉启动瞬间的 CPU/内存尖峰，而不是公平调度。
//   - 同一上游（Group）内仍然串行 + BatchGap：避免把某个上游打成雪崩（W3-24 的真约束）。
//   - 单条失败不影响其余；结果按输入顺序回填。

// batchHook 是测试探针（生产恒为 nil）：在「持有全局闸门」期间被调用，
// 用于观测两批并发任务是否真的共享同一把闸门。nil 时零开销。
var batchHook func()

// BackgroundConcurrency 是后台批量任务同时运行的插件进程上限。
//
// 取 4：实测 20 个插件同时 spawn 会让冷启动从 ~1s 涨到 ~6s（W3-63），
// 而 4 并发既能把发现阶段压到 ~600ms，又不会把 CPU/磁盘打满。
const BackgroundConcurrency = 4

// BatchOpts 是一次后台批处理的选项。
type BatchOpts struct {
	// Concurrency 并发上限，<=0 用 BackgroundConcurrency。
	Concurrency int
	// Gap 同组（Group）相邻两条之间的间隔，<=0 用 BatchGap；<0 表示不留间隔。
	Gap time.Duration
}

// BatchItem 是批处理的一条任务：跑一次控制面调用。
type BatchItem struct {
	PluginID string
	// Group 是并发分组键（应填渠道实例 ID，见 Job.Group 的说明）；空则按 PluginID 归组。
	Group  string
	Method string
	Params any
}

// RunBatch 并发执行一批后台控制面调用，返回与输入同序的结果。
//
// 这是 core 内**唯一**的批量进程拉起入口——新增「启动时批量取数」的需求请用它，
// 不要再自建 `make(chan struct{}, N)`。
func (m *Manager) RunBatch(ctx context.Context, items []BatchItem, opts BatchOpts) ([]jsonl.Msg, []error) {
	out := make([]jsonl.Msg, len(items))
	errs := make([]error, len(items))
	if len(items) == 0 {
		return out, errs
	}
	conc := opts.Concurrency
	if conc <= 0 {
		conc = BackgroundConcurrency
	}
	gap := opts.Gap
	if gap == 0 {
		gap = BatchGap
	}
	if gap < 0 {
		gap = 0
	}

	// 全局并发闸门：**Manager 级共享**（见 bgGate 注释）。
	// 若调用方显式要更小的并发，用一把临时的窄门把共享门包一层即可——
	// 但容量绝不能超过共享门，否则多路批量任务叠加会突破全局上限。
	gate := m.bgGate
	narrow := conc < cap(m.bgGate)
	var local chan struct{}
	if narrow {
		local = make(chan struct{}, conc)
	}

	// 同组串行：每个组一个顺序执行者，组间共享 gate 并发。
	groups := make(map[string][]int, len(items))
	order := make([]string, 0, len(items))
	for i, it := range items {
		key := it.Group
		if key == "" {
			key = it.PluginID
		}
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], i)
	}

	var wg sync.WaitGroup
	for _, key := range order {
		idxs := groups[key]
		wg.Add(1)
		go func(idxs []int) {
			defer wg.Done()
			for k, i := range idxs {
				if ctx.Err() != nil {
					errs[i] = ctx.Err()
					continue
				}
				if k > 0 && gap > 0 {
					select {
					case <-time.After(gap):
					case <-ctx.Done():
						errs[i] = ctx.Err()
						continue
					}
				}
				if local != nil {
					select {
					case local <- struct{}{}:
					case <-ctx.Done():
						errs[i] = ctx.Err()
						continue
					}
				}
				select {
				case gate <- struct{}{}:
				case <-ctx.Done():
					if local != nil {
						<-local
					}
					errs[i] = ctx.Err()
					continue
				}
				// 测试探针：仅在测试里非 nil，用于观测「持有闸门期间」的真实并发数。
				// nil 时是零开销分支，不影响生产路径。
				if batchHook != nil {
					batchHook()
				}
				out[i], errs[i] = m.controlCall(ctx, items[i].Group, items[i].PluginID, items[i].Method, items[i].Params)
				<-gate
				if local != nil {
					<-local
				}
			}
		}(idxs)
	}
	wg.Wait()
	return out, errs
}

// ToolExecOptions 一次工具 CLI 调用请求（W3-96：工具 = 普通 CLI 命令，args 进、stdout 出）。
type ToolExecOptions struct {
	Command string            // 工具 id（--command 的值）
	Args    []string          // `tool ... -- <args>` 中 `--` 之后的工具自定义参数（agent-hook 已转换好）
	DataDir string            // --data（缺省 m.pluginDataDir）
	Auth    string            // --auth（选中账号的插件侧 uid；空则不传）
	Config  string            // --config（渠道有效配置 JSON；空则不传）
	Proxy   string            // --proxy（仅当渠道未显式配置代理时由 core 注入时为非空）
	Trace   string            // --trace（空则不传，交给环境变量）
	Env     map[string]string // 附加环境变量（WW3_TRACE 等），在 core 环境之上
	Timeout time.Duration     // 0 = DefaultTimeout；超时后强杀进程
}

// ToolExecResult 工具 CLI 执行结果。
type ToolExecResult struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	TimedOut bool   `json:"timed_out"`
	Duration int64  `json:"duration_ms"`
}

// ToolStdoutMax 是工具 stdout 读取上限（超出的部分丢弃并标记截断，由调用方按坏 JSON 处理）。
const ToolStdoutMax = 8 << 20

// RunTool 按 W3-96 契约以普通 CLI 方式执行插件工具命令：
//
//	<exe> [entry args] tool [--data D] [--auth A] [--config C] [--proxy P] [--trace T] --command <id> -- <args...>
//
// stdout 由调用方解析为单个 JSON 对象；stderr 为诊断；退出码语义由 agent-hook 映射。
// 与 RT.Call 不同，这里**不**走 call / JSONL 协议——工具就是普通命令行。
func (m *Manager) RunTool(ctx context.Context, pluginID string, o ToolExecOptions) (*ToolExecResult, error) {
	m.mu.Lock()
	p, ok := m.plugins[pluginID]
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("插件未安装: %s", pluginID)
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	// 每插件并发上限（同 call 的配额）；工具不走后台批处理闸门，但受 max_workers 约束。
	if err := m.acquire(ctx, pluginID, p.Met.Execution.MaxWorkers); err != nil {
		return nil, err
	}
	defer m.release(pluginID)

	argv := append([]string{}, p.Args...)
	argv = append(argv, "tool", "--data", m.PluginDataDir(pluginID))
	if o.Auth != "" {
		argv = append(argv, "--auth", o.Auth)
	}
	if o.Config != "" {
		argv = append(argv, "--config", o.Config)
	}
	if o.Proxy != "" {
		argv = append(argv, "--proxy", o.Proxy)
	}
	if o.Trace != "" {
		argv = append(argv, "--trace", o.Trace)
	}
	argv = append(argv, "--command", o.Command, "--")
	argv = append(argv, o.Args...)

	env := append([]string{}, "WW3_DATA="+m.PluginDataDir(pluginID))
	env = append(env, debugEnv()...)
	env = append(env, m.coreEnv()...)
	for k, v := range o.Env {
		env = append(env, k+"="+v)
	}
	cmd := exec.CommandContext(ctx, p.Exe, argv...)
	cmd.Env = append(os.Environ(), env...)
	var out, errb limitedBuffer
	out.limit, errb.limit = ToolStdoutMax, 1<<20
	cmd.Stdout, cmd.Stderr = &out, &errb
	start := time.Now()
	runErr := cmd.Run()
	dur := time.Since(start).Milliseconds()
	res := &ToolExecResult{Stdout: out.String(), Stderr: errb.String(), Duration: dur}
	if ctx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.ExitCode = -1
		return res, nil
	}
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			res.ExitCode = ee.ExitCode()
			return res, nil
		}
		// 启动失败（exe 不存在/权限等）
		return nil, runErr
	}
	return res, nil
}

// limitedBuffer 是有读取上限的 bytes.Buffer（超出部分丢弃并标记 truncated）。
type limitedBuffer struct {
	buf       []byte
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(b.buf) < b.limit {
		n := b.limit - len(b.buf)
		if n > len(p) {
			n = len(p)
		}
		b.buf = append(b.buf, p[:n]...)
		if n < len(p) {
			b.truncated = true
		}
	} else {
		b.truncated = true
	}
	return len(p), nil
}
func (b *limitedBuffer) String() string { return string(b.buf) }
