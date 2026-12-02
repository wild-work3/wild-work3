// Package store 实现插件分发与升级管理（W3-58 单版本布局）：
// 下载校验 → 备份旧目录为 zip → 清空 → 释放新包 → 入口自报对表。
// 只负责「分发」，不负责运行时监督（后者在 core 的 runtime 包）。
//
// 与 W3-08/W3-38 旧实现的根本差异：
//   - **单版本**：`plugins/<id>/` 一个目录，不按版本分层，没有 `current`/`previous`；
//     升级就是「备份旧目录 → 清空 → 铺新内容」，不提供多版本激活/回滚。
//   - **不落 manifest.json**：发布包内不再带清单；装好后跑一次入口的 `manifest` 与注册条目对表
//     （`verifyEntry`），失败即回退到刚打的备份。
//   - **无 kind 分类**（插槽制）：目录名就是插件 ID，身份由 manifest 自报；
//     一个插件可以同时是拦截器/模型服务/工具，不再有「装到哪个分类目录」的问题。
package store

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"wild-work3/main/gateway/internal/registry"
)

// 清单类型统一用 registry.PluginEntry / registry.VersionEntry（W3-48 v2）。

// Deps 一次安装所需的分发参数。
type Deps struct {
	Proxies     []string          // 下载代理前缀（与直连并发竞速）
	AllowHosts  map[string]bool   // host allowlist；空表=不限制（仅本地测试/手工装包）
	ProtocolVer int               // 当前 IPC 协议版本（版本门用）
	GatewayVer  string            // 当前 gateway 版本（版本门用）
	Opt         registry.Options  // 竞速判据
	OnProgress  registry.Progress // 可为 nil
	// Locator 发布包定位器（注册文件只给 repo + version + file，地址由发布页解析）
	Locator *registry.Locator
}

// Installed 已安装插件状态。
// Slots 由入口自报的 manifest 推导（model/hook/ui/tool），取代旧 channel/hook 分类。
type Installed struct {
	ID           string   `json:"id"`
	Slots        []string `json:"slots,omitempty"`
	Version      string   `json:"version,omitempty"` // 入口自报的版本（安装时写入 meta 文件）
	InstalledAt  string   `json:"installed_at,omitempty"`
	Name         string   `json:"name,omitempty"`
	Description  string   `json:"description,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	Icon         string   `json:"icon,omitempty"`
	Color        string   `json:"color,omitempty"`
}

// Manager 插件目录管理器。
type Manager struct {
	root string
}

// New 创建（root = plugins 目录）。
func New(root string) *Manager { return &Manager{root: root} }

// entryMeta 是安装时记录的展示元数据（仅展示用途，不参与运行时决策）。
//
// W3-58：安装树里不再有 manifest.json（运行时元数据由 core 启动 spawn 取得）；
// 为了面板能列出已装插件而保留一个**极小的**元数据文件，内容只来自 registry 条目。
const entryMetaFile = ".meta.json"

// List 列出已安装插件（单版本目录，目录名即身份）。
func (m *Manager) List() ([]Installed, error) {
	ents, err := os.ReadDir(m.root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Installed
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		// 安装半成品（.tmp-*）与备份包（.bak.zip）不算已装插件；备份包是文件而非目录，天然不进这里。
		if strings.HasPrefix(name, ".") || strings.Contains(name, "@") || strings.HasSuffix(strings.ToLower(name), ".bak.zip") {
			continue
		}
		inst := Installed{ID: name}
		dir := filepath.Join(m.root, e.Name())
		if st, err := os.Stat(dir); err == nil {
			inst.InstalledAt = st.ModTime().UTC().Format(time.RFC3339)
		}
		if b, err := os.ReadFile(filepath.Join(dir, entryMetaFile)); err == nil {
			_ = json.Unmarshal(b, &inst) // 元数据坏了不影响「已安装」这一事实
			inst.ID = name
		}
		out = append(out, inst)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// DirOf 插件安装目录名（插槽制：裸插件 ID，无 @kind 后缀）。
func DirOf(id string) string { return id }

// Install 下载并安装一个插件（单版本目录）。
//
// 流程（每一步失败都不破坏现状）：
//  1. 版本门 + host allowlist；
//  2. 下载到 `plugins/.tmp-<id>/`，强制校验 sha256（注册表仓不验证，客户端验）；
//  3. 解压到暂存目录，解析入口（entry.json 或唯一可执行文件）；
//  4. 停用旧目录：整体打包成 `<id>-<旧版本>.bak.zip`，然后清空（保留备份包）；
//  5. 铺新内容，跑入口 `manifest` 与注册条目对表；
//  6. 对表失败 → 用备份包还原并返回错误。
func (m *Manager) Install(p registry.PluginEntry, ver registry.VersionEntry, d Deps) (string, error) {
	if ver.Version == "" {
		return "", fmt.Errorf("注册文件缺 version")
	}
	if err := registry.CheckGate(p, ver, d.ProtocolVer, d.GatewayVer); err != nil {
		return "", err
	}
	if d.Locator == nil {
		return "", fmt.Errorf("未配置发布包定位器")
	}
	urls, err := d.Locator.URLs(context.Background(), p.Repo, ver)
	if err != nil {
		return "", err
	}
	urls = allow(urls, d.AllowHosts)
	if len(urls) == 0 {
		return "", fmt.Errorf("注册条目 %s %s 没有可用源（主机均不在允许列表内）", p.ID, ver.Version)
	}
	tmpDir := filepath.Join(m.root, ".tmp-"+p.ID)
	_ = os.RemoveAll(tmpDir)
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	pkg := filepath.Join(tmpDir, "pkg")
	src, err := registry.FetchFile(context.Background(), urls, pkg, ver.SHA256, d.Opt, d.OnProgress)
	if err != nil {
		return "", fmt.Errorf("下载失败: %w", err)
	}
	stage := filepath.Join(tmpDir, "x")
	if strings.HasSuffix(strings.ToLower(ver.File), ".zip") {
		if err := unzip(pkg, stage); err != nil {
			return "", fmt.Errorf("解压失败: %w", err)
		}
	} else {
		// 裸二进制：文件名即安装后的入口名（W3-58：不再有包内 manifest.json 提供这一信息）
		if err := os.MkdirAll(stage, 0o755); err != nil {
			return "", err
		}
		name := filepath.Base(ver.File)
		if name == "" || name == "." || name == string(filepath.Separator) {
			return "", fmt.Errorf("注册文件 file 非法: %q", ver.File)
		}
		if err := moveFile(pkg, filepath.Join(stage, name)); err != nil {
			return "", fmt.Errorf("放置二进制失败: %w", err)
		}
	}
	entry, err := pickEntry(stage)
	if err != nil {
		return "", err
	}
	if err := m.swap(p.ID, ver.Version, stage, entry, p); err != nil {
		return src, err
	}
	return src, nil
}

// InstallLocal 从本地文件安装一个官方样板（main.zip 内，不下载、不校验 sha256——
// 由 main.zip 自身的摘要背书），但仍然核对 manifest 与二进制自报身份。
func (m *Manager) InstallLocal(exePath string, manifest []byte) (Installed, error) {
	var man struct {
		ID           string         `json:"id"`
		Version      string         `json:"version"`
		Name         string         `json:"name"`
		Description  string         `json:"description"`
		Icon         string         `json:"icon"`
		Color        string         `json:"color"`
		Capabilities map[string]any `json:"capabilities"`
	}
	if err := json.Unmarshal(manifest, &man); err != nil {
		return Installed{}, fmt.Errorf("manifest 解析失败: %w", err)
	}
	if man.ID == "" || man.Version == "" {
		return Installed{}, fmt.Errorf("manifest 缺 id/version")
	}
	tmp, err := os.MkdirTemp(m.root, ".tmp-"+man.ID+"-")
	if err != nil {
		return Installed{}, err
	}
	defer os.RemoveAll(tmp)
	// 官方样板在 main.zip 里是「exe + 同词干资产」成对放的（`<词干>.manifest.json` 与
	// 可能存在的 `<词干>.*` 资源），只搬同一词干的文件——main.zip 里同时躺着多个插件。
	if err := copySiblings(exePath, tmp); err != nil {
		return Installed{}, fmt.Errorf("拷贝 %s 及其资产失败: %w", filepath.Base(exePath), err)
	}
	p := registry.PluginEntry{ID: man.ID, Type: registry.TypePlugin, Name: man.Name, Description: man.Description,
		Icon: man.Icon, Color: man.Color, Capabilities: man.Capabilities}
	if err := m.swap(man.ID, man.Version, tmp, "", p); err != nil {
		return Installed{}, err
	}
	return Installed{ID: man.ID, Version: man.Version, Name: man.Name}, nil
}

// copySiblings 把 exe 本体与**同词干**的伴生文件搬进目标目录（安装目录内路径原样保留）。
//
// 「同词干」= 文件名去掉扩展名后与入口相同（`<stem>.plugin.json`、`<stem>.json` 等）。
// 不能整目录搬：main.zip 里同时放着 core、多个官方样板与它们各自的清单。
func copySiblings(exePath, dstDir string) error {
	dir := filepath.Dir(exePath)
	stem := strings.TrimSuffix(filepath.Base(exePath), filepath.Ext(exePath))
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name != filepath.Base(exePath) && !strings.HasPrefix(name, stem+".") {
			continue
		}
		if err := moveFile(filepath.Join(dir, name), filepath.Join(dstDir, name)); err != nil {
			return err
		}
	}
	return nil
}

// pickEntry 在暂存目录里定位入口（与 core 的 runtime.EntryOf 同口径，但会在暂存目录内解析相对路径）。
func pickEntry(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "entry.json"))
	if err == nil {
		var ef struct {
			Exe  string   `json:"exe"`
			Args []string `json:"args"`
		}
		if err := json.Unmarshal(b, &ef); err != nil {
			return "", fmt.Errorf("entry.json 解析失败: %w", err)
		}
		if strings.TrimSpace(ef.Exe) == "" {
			return "", fmt.Errorf("entry.json 缺 exe 字段")
		}
		if filepath.IsAbs(ef.Exe) {
			return ef.Exe, nil // 用户自备解释器：绝对路径原样
		}
		return filepath.Join(dir, filepath.FromSlash(ef.Exe)), nil
	}
	if !os.IsNotExist(err) {
		return "", fmt.Errorf("读 entry.json 失败: %w", err)
	}
	cands, err := exeCandidates(dir)
	if err != nil {
		return "", err
	}
	switch len(cands) {
	case 0:
		return "", fmt.Errorf("包内没有可执行文件，也没有 entry.json")
	case 1:
		return filepath.Join(dir, cands[0]), nil
	default:
		return "", fmt.Errorf("入口不明确（%d 个可执行文件 %v），多文件插件必须提供 entry.json", len(cands), cands)
	}
}

// swap 用暂存内容替换单版本目录，并保留旧版为备份 zip。
func (m *Manager) swap(id, version, stage, entry string, p registry.PluginEntry) error {
	dst := filepath.Join(m.root, DirOf(id))
	var backup string
	if hasContent(dst) {
		old := metaVersion(dst)
		if old == "" {
			old = "unknown"
		}
		backup = filepath.Join(m.root, fmt.Sprintf("%s-%s.bak.zip", id, old))
		_ = os.Remove(backup) // 同版本重装会覆盖上一份备份
		if err := zipDir(dst, backup); err != nil {
			return fmt.Errorf("备份旧版本失败（保留现状）: %w", err)
		}
		// 清空除备份（备份在父目录，不在插件目录内）以外的全部内容
		ents, err := os.ReadDir(dst)
		if err != nil {
			return err
		}
		for _, e := range ents {
			if err := os.RemoveAll(filepath.Join(dst, e.Name())); err != nil {
				return fmt.Errorf("清理旧版本失败（备份已留存 %s）: %w", filepath.Base(backup), err)
			}
		}
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	if err := copyTree(stage, dst); err != nil {
		return m.restore(dst, backup, fmt.Errorf("铺放新版本失败: %w", err))
	}
	if err := verifyEntry(dst, id, version); err != nil {
		return m.restore(dst, backup, err)
	}
	// 安装期元数据：只用于面板展示（运行时元数据由 core spawn 取得）
	meta := Installed{
		ID: id, Version: version, Name: p.Name,
		Description: p.Description, Icon: p.Icon, Color: p.Color,
		InstalledAt: time.Now().UTC().Format(time.RFC3339),
	}
	if p.Capabilities != nil {
		for k, v := range p.Capabilities {
			if list, ok := v.([]any); ok {
				_ = k
				for _, it := range list {
					if s, ok := it.(string); ok {
						meta.Capabilities = append(meta.Capabilities, s)
					}
				}
			}
		}
	}
	if b, err := json.MarshalIndent(meta, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(dst, entryMetaFile), b, 0o644)
	}
	return nil
}

// restore 用备份还原安装目录（备份不存在则只清空，避免留下半套文件）。
func (m *Manager) restore(dst, backup string, cause error) error {
	ents, _ := os.ReadDir(dst)
	for _, e := range ents {
		_ = os.RemoveAll(filepath.Join(dst, e.Name()))
	}
	if backup == "" {
		return cause
	}
	if err := unzip(backup, dst); err != nil {
		return fmt.Errorf("%v；且用备份 %s 还原失败: %w", cause, filepath.Base(backup), err)
	}
	return fmt.Errorf("%v（已用备份 %s 还原）", cause, filepath.Base(backup))
}

// verifyEntry 跑一次入口的 `manifest`，校验它自报的身份/版本与注册条目一致（W3-58 取代包内清单）。
func verifyEntry(dir, id, version string) error {
	entry, err := pickEntry(dir)
	if err != nil {
		return err
	}
	args := []string{"manifest"}
	if ef, e := os.ReadFile(filepath.Join(dir, "entry.json")); e == nil {
		var v struct {
			Args []string `json:"args"`
		}
		if json.Unmarshal(ef, &v) == nil && len(v.Args) > 0 {
			args = append(append([]string{}, v.Args...), "manifest")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, entry, args...)
	c.Dir = dir
	out, err := c.Output()
	if err != nil {
		return fmt.Errorf("入口无法运行 manifest: %w", err)
	}
	var man struct {
		ID      string `json:"id"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(out, &man); err != nil {
		return fmt.Errorf("manifest 输出不是合法 JSON: %w", err)
	}
	if man.ID != id {
		return fmt.Errorf("manifest id 不匹配: 期望 %s 实际 %s", id, man.ID)
	}
	if man.Version != "" && man.Version != version {
		return fmt.Errorf("manifest version 与注册条目不符: 注册 %s 二进制 %s", version, man.Version)
	}
	return nil
}

// metaVersion 读安装目录里记录的版本（仅用于备份命名）。
func metaVersion(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, entryMetaFile))
	if err != nil {
		return ""
	}
	var v struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(b, &v)
	return v.Version
}

// Uninstall 卸载插件：**整目录删除即等于「只退软件」**——可变量都在共享 data 目录里（W3-58）。
func (m *Manager) Uninstall(id string) error {
	dir := filepath.Join(m.root, DirOf(id))
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return nil
}

// ---- 内部辅助 ----

// hasContent 判断目录里是否有除备份/元数据之外的实体（空目录不算已安装）。
func hasContent(dir string) bool {
	ents, err := os.ReadDir(dir)
	return err == nil && len(ents) > 0
}

// exeCandidates 列出插件目录根下的入口候选（忽略升级备份与安装半成品）。
//
// 判定顺序：① 有 entry.json 时由它指定（多文件插件）；② 否则挑「内容真的是可执行体」的文件。
//
// 不能按扩展名判：发布资产名是 `<id>-<ver>-<os>-<arch>`（如 kilo-1.0.1-linux-amd64），
// filepath.Ext 会把它当成 `.1-linux-amd64`，任何白名单都会被真实文件名绕过。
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

// isExecutable 判定是否可当作入口。
//
// 两道判据（任一命中即可，**不依赖交付物词干**）：
//  ① 文件头是可执行体魔数：PE(MZ)/ELF/Mach-O/shebang；
//  ② 扩展名是 shell 脚本（.bat/.cmd/.sh）——脚本正文是文本，无法按魔数识别，只能认扩展名。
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
	// PE/COFF："MZ"
	if b[0] == 'M' && b[1] == 'Z' {
		return true
	}
	// ELF：0x7F 'E' 'L' 'F'
	if b[0] == 0x7F && b[1] == 'E' && b[2] == 'L' && b[3] == 'F' {
		return true
	}
	// Unix 脚本："#!"
	if b[0] == '#' && b[1] == '!' {
		return true
	}
	// Mach-O 魔数（小端/大端、32/64 位、fat）
	switch b {
	case [4]byte{0xFE, 0xED, 0xFA, 0xCE}, [4]byte{0xFE, 0xED, 0xFA, 0xCF},
		[4]byte{0xCE, 0xFA, 0xED, 0xFE}, [4]byte{0xCF, 0xFA, 0xED, 0xFE},
		[4]byte{0xCA, 0xFE, 0xBA, 0xBE}:
		return true
	}
	return false
}

// moveFile 把 src 移到 dst（跨盘退化为复制），并**保守一个可执行权限位**。
//
// 为什么要手动 Chmod：`FetchFile` 下载的临时文件是 0644，`os.Rename` 会原样保留这个权限，
// 于是 Linux/macOS 上装好的插件**不可执行**（Windows 没有权限位，本机永远测不出来）。
// 发布资产都是可执行体，所以直接补 0755。
func moveFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return os.Chmod(dst, 0o755)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = os.Chmod(dst, 0o755) // umask 可能把位又压掉，显式再补一次
	return os.Remove(src)
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		tgt := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(tgt, 0o755)
		}
		return moveFile(p, tgt)
	})
}

// zipDir 把目录整体打包（升级备份用；只用于「回退到上一版」这一明确目的）。
func zipDir(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	err = filepath.Walk(src, func(p string, info os.FileInfo, werr error) error {
		if werr != nil {
			return werr
		}
		rel, err := filepath.Rel(src, p)
		if err != nil || rel == "." {
			return err
		}
		if info.IsDir() {
			_, err := zw.Create(rel + "/")
			return err
		}
		w, err := zw.Create(rel)
		if err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(w, in)
		return err
	})
	if err != nil {
		zw.Close()
		return err
	}
	return zw.Close()
}

func allow(urls []string, hosts map[string]bool) []string {
	if len(hosts) == 0 {
		return urls
	}
	var out []string
	for _, u := range urls {
		parsed, err := url.Parse(u)
		if err != nil {
			continue
		}
		if hosts[strings.ToLower(parsed.Hostname())] {
			out = append(out, u)
		}
	}
	return out
}

func sha256File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Extract 解压 zip 到 dest（gw 更新 main.zip 时用）。
// 路径穿越与炸弹上限同 unzip 规则。
func Extract(src, dest string) error { return unzip(src, dest) }

const (
	maxZipEntries = 4096      // 条目数上限（插件包就一个 exe + 少量资产）
	maxZipBytes   = 512 << 20 // 解压后总大小上限 512MiB
	maxZipOneFile = 256 << 20 // 单文件上限
)

func unzip(src, dest string) error {
	r, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer r.Close()
	if len(r.File) > maxZipEntries {
		return fmt.Errorf("包内条目过多（%d > %d）", len(r.File), maxZipEntries)
	}
	var total int64
	for _, f := range r.File {
		p := filepath.Join(dest, f.Name)
		if !strings.HasPrefix(p, filepath.Clean(dest)+string(os.PathSeparator)) {
			return fmt.Errorf("非法路径（疑似路径穿越）: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(p, 0o755)
			continue
		}
		if int64(f.UncompressedSize64) > maxZipOneFile {
			return fmt.Errorf("包内单文件过大: %s", f.Name)
		}
		total += int64(f.UncompressedSize64)
		if total > maxZipBytes {
			return fmt.Errorf("解压后总体积超限（>%d 字节）", maxZipBytes)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			rc.Close()
			return err
		}
		// 声明长度不可信：实读也卡上限，防虚报 UncompressedSize 的炸弹
		_, err = io.Copy(out, io.LimitReader(rc, maxZipOneFile+1))
		out.Close()
		rc.Close()
		if err != nil {
			return err
		}
		if st, _ := os.Stat(p); st != nil && st.Size() > maxZipOneFile {
			return fmt.Errorf("包内实际文件过大: %s", f.Name)
		}
	}
	return nil
}

// atomicWrite 原子写文件（tmp + rename）。
func atomicWrite(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
