// Package stat core 侧记账：用量/积分双流水（JSONL 追加，按日 + 按渠道分文件）。
//
// 术语（W3-40）：全项目统一叫 stat。旧版 dev 里叫 ledger，仅为历史叫法；
// 本包与之语义等价（记账唯一事实源，`/core/usage`、`/core/stats` 的数据源）。
//
// 文件布局（W3-58）：**单目录平铺**，全部信息在文件名里。
//
//	<stat>/usage@<channel_id>@<YYYYMMDD>.jsonl    每行省略 channel_id，含 account_uid
//	<stat>/credit@<channel_id>@<YYYYMMDD>.jsonl
//	<stat>/fail@<YYYYMMDD>.jsonl                  全部失败（含无法归渠道的），行内带 channel_id
//	<stat>/snapshot@credit.json                   积分差分快照（跨日状态）
//
// 为什么平铺（取代 W3-46 的「前缀/日期/渠道」三层）：统计统一落在共享的 data/stats/，
// 目录本身不再表达任何维度（用户 m00670 决议，见 AGENTS W3-58）。
package stat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// UsageRecord 一条用量流水（写盘时 ChannelID 落进文件名，故带 omitempty）。
type UsageRecord struct {
	TS                  string `json:"ts"`
	RequestID           string `json:"request_id,omitempty"`
	ConversationID      string `json:"conversation_id,omitempty"`
	ChannelID           string `json:"channel_id,omitempty"`
	AccountUID          string `json:"account_uid,omitempty"`
	Model               string `json:"model"`
	PromptTokens        int    `json:"prompt_tokens"`
	CompletionTokens    int    `json:"completion_tokens"`
	TotalTokens         int    `json:"total_tokens"`
	PromptReported      bool   `json:"prompt_reported,omitempty"`
	CompletionReported  bool   `json:"completion_reported,omitempty"`
	TotalReported       bool   `json:"total_reported,omitempty"`
	PromptEstimated     bool   `json:"prompt_estimated,omitempty"`
	CompletionEstimated bool   `json:"completion_estimated,omitempty"`
	TotalEstimated      bool   `json:"total_estimated,omitempty"`
	CachedTokens        int    `json:"cached_tokens,omitempty"`
	CachedReported      bool   `json:"cached_reported,omitempty"`
	CacheWriteTokens    int    `json:"cache_write_tokens,omitempty"`
	CacheWriteReported  bool   `json:"cache_write_reported,omitempty"`
	TimeMs              int64  `json:"time_ms,omitempty"`
	FirstTokenMs        int64  `json:"first_token_ms,omitempty"`
	OK                  bool   `json:"ok"`
	ErrKind             string `json:"err_kind,omitempty"`
}

// CreditRecord 一条积分变动流水。
//
// Kind 是差分记账的归因（earn/spend/expire，旧版 CreditEntry.Kind），Note 是条目名等
// 可读备注（旧版 CreditEntry.Note）。Delta 正=入项、负=消耗/过期，与旧版 Amount 同号。
type CreditRecord struct {
	TS         string   `json:"ts"`
	AccountUID string   `json:"account_uid"`
	ChannelID  string   `json:"channel_id,omitempty"`
	Item       string   `json:"item,omitempty"`
	Unit       string   `json:"unit,omitempty"`
	Kind       string   `json:"kind,omitempty"` // earn | spend | expire
	Before     *float64 `json:"before,omitempty"`
	After      *float64 `json:"after,omitempty"`
	Delta      *float64 `json:"delta,omitempty"`
	Note       string   `json:"note,omitempty"`
}

// FailRecord 一条失败记录（ok=false 的那些，落盘保留，重启后可查）。
//
// 与 usage 流水的区别：usage 的渠道归属在文件名上，无法归渠道的失败（路由未命中）
// 只能落进 `_none.jsonl`，面板看起来是一个假渠道；失败日志把 channel_id 放在行内，
// 允许为空，便于单表排查「哪个渠道在报错、哪些请求根本没路由出去」。
type FailRecord struct {
	TS             string `json:"ts"`
	RequestID      string `json:"request_id,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	ChannelID      string `json:"channel_id,omitempty"`
	AccountUID     string `json:"account_uid,omitempty"`
	Model          string `json:"model"`
	ErrKind        string `json:"err_kind,omitempty"`
	Message        string `json:"message,omitempty"` // 上游错误摘要（截断；不含凭据，见 §9 红线）
	TimeMs         int64  `json:"time_ms,omitempty"`
	FirstTokenMs   int64  `json:"first_token_ms,omitempty"`
}

// ToolRecord 一条工具调用台账（W3-66 工具总线的审计流水）。
//
// 与 usage 的区别：工具是**插件级**的，不属于任何渠道实例，所以不按渠道分文件；
// 一天一个文件，插件/工具名放在行内（和 fail 同形）。
// 入参/出参只记**字节数与摘要**，不落原文——工具参数里可能有用户数据（§9 红线）。
type ToolRecord struct {
	TS        string `json:"ts"`
	RequestID string `json:"request_id,omitempty"` // 一次调用一个随机 ID，便于与 core 日志对照
	PluginID  string `json:"plugin_id"`
	ToolID    string `json:"tool_id"`
	Method    string `json:"method,omitempty"` // 实际派发的控制面方法
	OK        bool   `json:"ok"`
	ErrKind   string `json:"err_kind,omitempty"`
	Message   string `json:"message,omitempty"` // 失败摘要（截断，不含凭据）
	ParamsLen int    `json:"params_len,omitempty"`
	ResultLen int    `json:"result_len,omitempty"`
	TimeMs    int64  `json:"time_ms,omitempty"`
	Source    string `json:"source,omitempty"` // http | api（谁触发的）
}

// keepDays 流水保留天数（启动时删更早的日目录 / 失败日志 / 工具台账）。
const keepDays = 7

// 目录/文件名约定（都是契约的一部分：改名迁移与查询都按这里走）。
//
// 注意 `unknownChannel` 用 `@none` 形态：渠道 ID 的合法字符集（api.go channelIDPattern）
// 不允许 `@`，故不可能与真实渠道撞名；旧值 `_none` 会被 `_` 开的合法 ID 撞上。
const (
	fileUsage       = "usage"
	fileCredit      = "credit"
	fileFail        = "fail"
	fileTool        = "tool"  // 工具调用台账（单文件，插件/工具名在行内）
	unknownChannel  = "@none" // 无法归渠道的记录独占一个文件名，避免与真实渠道 ID 冲突
	failMessageCap  = 500     // 错误摘要截断长度
	lineScannerSize = 4 << 20 // 单行上限（宽请求的 usage 行也就几百字节）
)

// Book 双流水（按日 + 按渠道分文件）。
//
// 不持有任何写句柄：每条记录 open/write/close 一次。这样
//   - 崩溃不丢账（写完即落盘，无缓冲区）；
//   - Windows 下改名不会被已打开句柄挡住（陷阱 24/52 的根因）；
//   - 跨日/跨渠道自然切换，不需要轮转状态机。
//
// 记账频率是「每轮对话/每次余额刷新」，几十次 open 的代价可忽略。
type Book struct {
	mu  sync.Mutex
	dir string
}

// Open 打开（或创建）流水目录。
func Open(dir string) (*Book, error) {
	migrateLegacyDir(dir) // 旧目录名 ledger/ → stat/（W3-40 术语统一，账不能丢）
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	l := &Book{dir: dir}
	l.cleanupDays()
	return l, nil
}

// nowTS 记账时间戳：本地时区 + 偏移（RFC3339）。
//
// 用本地时间而不是 UTC，是因为面板按 `TS[:10]` 与本地「今天」比对
// （views.go 的 statsView/usageView），UTC 在 UTC+8 的 00:00~08:00 会被算成昨天。
func nowTS() string { return time.Now().Format(time.RFC3339) }

// dayOfTS 从记录时间戳取本地日期（写目录用）；解析失败退回今天。
func dayOfTS(ts string) string {
	if t, ok := parseTS(ts); ok {
		return t.Local().Format(dayLayout)
	}
	return time.Now().Format(dayLayout)
}

// AppendUsage 记一条用量。
func (l *Book) AppendUsage(r UsageRecord) {
	if r.TS == "" {
		r.TS = nowTS()
	}
	day, ch := dayOfTS(r.TS), r.ChannelID
	r.ChannelID = "" // 归属落在文件名上，行内不重复（省 8~13% 行宽）
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.appendLine(l.usageFile(parseDayOrNow(day), ch), b)
}

// AppendCredit 记一条积分变动。
func (l *Book) AppendCredit(r CreditRecord) {
	if r.TS == "" {
		r.TS = nowTS()
	}
	day, ch := dayOfTS(r.TS), r.ChannelID
	r.ChannelID = ""
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.appendLine(l.creditFile(parseDayOrNow(day), ch), b)
}

// AppendFail 记一条失败（每天一个文件，渠道放在行内，允许为空）。
func (l *Book) AppendFail(r FailRecord) {
	if r.TS == "" {
		r.TS = nowTS()
	}
	if len(r.Message) > failMessageCap {
		r.Message = r.Message[:failMessageCap]
	}
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.appendLine(l.failFile(parseDayOrNow(dayOfTS(r.TS))), b)
}

// AppendTool 记一条工具调用（每天一个文件，插件/工具放在行内）。
func (l *Book) AppendTool(r ToolRecord) {
	if r.TS == "" {
		r.TS = nowTS()
	}
	if len(r.Message) > failMessageCap {
		r.Message = r.Message[:failMessageCap]
	}
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.appendLine(l.toolFile(parseDayOrNow(dayOfTS(r.TS))), b)
}

// appendLine 追加一行并立即关闭（不传 bufio：单行写没必要）。调用方须持锁。
func (l *Book) appendLine(path string, raw []byte) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(raw, '\n'))
	_ = f.Close()
}

// QueryUsage 读最近 days 天用量（平铺文件名按日期筛选，行内补回 channel_id）。
func (l *Book) QueryUsage(days int) []UsageRecord {
	if days <= 0 {
		days = 7
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	var out []UsageRecord
	l.scanDay(fileUsage, cutoff, func(ch string, line []byte) {
		var r UsageRecord
		if json.Unmarshal(line, &r) != nil {
			return
		}
		if t, ok := parseTS(r.TS); ok && t.Before(cutoff) {
			return
		}
		if ch != unknownChannel { // "@none" 保持空渠道，沿用「无渠道记录不计入渠道维度」
			r.ChannelID = ch
		}
		out = append(out, r)
	})
	return out
}

// QueryCredits 读最近 days 天积分流水。
func (l *Book) QueryCredits(days int) []CreditRecord {
	if days <= 0 {
		days = 7
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	var out []CreditRecord
	l.scanDay(fileCredit, cutoff, func(ch string, line []byte) {
		var r CreditRecord
		if json.Unmarshal(line, &r) != nil {
			return
		}
		if t, ok := parseTS(r.TS); ok && t.Before(cutoff) {
			return
		}
		if ch != unknownChannel {
			r.ChannelID = ch
		}
		out = append(out, r)
	})
	return out
}

// QueryFails 读最近 days 天失败日志（最新在前，最多 limit 条；limit<=0 不限）。
func (l *Book) QueryFails(days, limit int) []FailRecord {
	if days <= 0 {
		days = 7
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	// 收集保留窗口内的失败文件，**按日期从新到旧**处理
	type dayFile struct{ day, path string }
	var files []dayFile
	ents, err := os.ReadDir(l.dir)
	if err != nil {
		return nil
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		if d, ok := parseDayFile(fileFail, e.Name()); ok && d >= cutoff.Format(dayLayout) {
			files = append(files, dayFile{d, filepath.Join(l.dir, e.Name())})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].day > files[j].day })
	var out []FailRecord
	for _, f := range files {
		var day []FailRecord // 文件内部是追加序（旧在前），单独反转后追加
		readLines(f.path, func(line []byte) {
			var r FailRecord
			if json.Unmarshal(line, &r) != nil {
				return
			}
			if t, ok := parseTS(r.TS); ok && t.Before(cutoff) {
				return
			}
			day = append(day, r)
		})
		for j := len(day) - 1; j >= 0; j-- {
			out = append(out, day[j])
			if limit > 0 && len(out) >= limit {
				return out
			}
		}
	}
	return out
}

// QueryTools 读最近 days 天的工具调用台账（**最新在前**，最多 limit 条；limit<=0 不限）。
//
// 与 QueryFails 同结构：按日期从新到旧处理文件，文件内部追加序（旧在前）单独反转后追加。
func (l *Book) QueryTools(days, limit int) []ToolRecord {
	if days <= 0 {
		days = 7
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	type dayFile struct{ day, path string }
	var files []dayFile
	ents, err := os.ReadDir(l.dir)
	if err != nil {
		return nil
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		if d, ok := parseDayFile(fileTool, e.Name()); ok && d >= cutoff.Format(dayLayout) {
			files = append(files, dayFile{d, filepath.Join(l.dir, e.Name())})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].day > files[j].day })
	var out []ToolRecord
	for _, f := range files {
		var day []ToolRecord
		readLines(f.path, func(line []byte) {
			var r ToolRecord
			if json.Unmarshal(line, &r) != nil {
				return
			}
			if t, ok := parseTS(r.TS); ok && t.Before(cutoff) {
				return
			}
			day = append(day, r)
		})
		for j := len(day) - 1; j >= 0; j-- {
			out = append(out, day[j])
			if limit > 0 && len(out) >= limit {
				return out
			}
		}
	}
	return out
}

// ToolSummary 是工具台账的聚合视图（面板「工具调用」页的头部统计）。
type ToolSummary struct {
	Days     int        `json:"days"`
	Total    int        `json:"total"`
	OK       int        `json:"ok"`
	Failed   int        `json:"failed"`
	AvgMs    int64      `json:"avg_ms"`
	ByTool   []ToolStat `json:"by_tool"`   // 按调用次数降序
	ByPlugin []ToolStat `json:"by_plugin"` // 按插件聚合（同一工具可能跨插件不存在，但插件维度便于归因）
}

// ToolStat 单个工具（或插件）的计数。
type ToolStat struct {
	PluginID string `json:"plugin_id"`
	ToolID   string `json:"tool_id,omitempty"`
	Total    int    `json:"total"`
	OK       int    `json:"ok"`
	Failed   int    `json:"failed"`
	AvgMs    int64  `json:"avg_ms"`
	LastTS   string `json:"last_ts,omitempty"`
}

// SummarizeTools 把台账聚成面板需要的汇总（只算最近 days 天）。
func (l *Book) SummarizeTools(days int) ToolSummary {
	if days <= 0 {
		days = 7
	}
	recs := l.QueryTools(days, 0)
	sum := ToolSummary{Days: days, Total: len(recs)}
	type acc struct {
		total, ok, failed int
		ms                int64
		last              string
	}
	byTool := map[string]*acc{}
	byPlug := map[string]*acc{}
	bump := func(m map[string]*acc, k string, r ToolRecord) {
		a := m[k]
		if a == nil {
			a = &acc{}
			m[k] = a
		}
		a.total++
		if r.OK {
			a.ok++
		} else {
			a.failed++
		}
		a.ms += r.TimeMs
		if r.TS > a.last {
			a.last = r.TS
		}
	}
	var sumMs int64
	for _, r := range recs {
		if r.OK {
			sum.OK++
		} else {
			sum.Failed++
		}
		sumMs += r.TimeMs
		bump(byTool, r.PluginID+"/"+r.ToolID, r)
		bump(byPlug, r.PluginID, r)
	}
	if sum.Total > 0 {
		sum.AvgMs = sumMs / int64(sum.Total)
	}
	for k, a := range byTool {
		pid, tid, _ := strings.Cut(k, "/")
		st := ToolStat{PluginID: pid, ToolID: tid, Total: a.total, OK: a.ok, Failed: a.failed, LastTS: a.last}
		if a.total > 0 {
			st.AvgMs = a.ms / int64(a.total)
		}
		sum.ByTool = append(sum.ByTool, st)
	}
	for k, a := range byPlug {
		st := ToolStat{PluginID: k, Total: a.total, OK: a.ok, Failed: a.failed, LastTS: a.last}
		if a.total > 0 {
			st.AvgMs = a.ms / int64(a.total)
		}
		sum.ByPlugin = append(sum.ByPlugin, st)
	}
	sortToolStats(sum.ByTool)
	sortToolStats(sum.ByPlugin)
	return sum
}

// sortToolStats 调用次数降序，同数按插件/工具名字典序（稳定可渲染）。
func sortToolStats(s []ToolStat) {
	sort.Slice(s, func(i, j int) bool {
		if s[i].Total != s[j].Total {
			return s[i].Total > s[j].Total
		}
		if s[i].PluginID != s[j].PluginID {
			return s[i].PluginID < s[j].PluginID
		}
		return s[i].ToolID < s[j].ToolID
	})
}

// scanDay 遍历平铺目录里 [cutoff 当天, 今天] 的指定类型流水文件，对每行回调 (渠道 ID, 行)。
//
// 只认严格命名的 `<kind>@<id>@<YYYYMMDD>.jsonl`：同目录还有 body-trace 等调试产物与
// 快照文件，绝不能按宽泛前缀或「结尾是数字」误删误读。
func (l *Book) scanDay(kind string, cutoff time.Time, fn func(ch string, line []byte)) {
	ents, err := os.ReadDir(l.dir)
	if err != nil {
		return
	}
	from := cutoff.Format(dayLayout)
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		ch, day, ok := parseChannelFile(kind, e.Name())
		if !ok || day < from {
			continue
		}
		readLines(filepath.Join(l.dir, e.Name()), func(line []byte) { fn(ch, line) })
	}
}

// dayStart 当天 00:00（本地时区）。
func dayStart(t time.Time) time.Time {
	t = t.Local()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// parseDayOrNow 把 `YYYYMMDD` 还原成当天零点；解析失败退回今天。
func parseDayOrNow(day string) time.Time {
	if t, err := time.ParseInLocation(dayLayout, day, time.Local); err == nil {
		return t
	}
	return dayStart(time.Now())
}

// readLines 逐行读一个 JSONL 文件（不存在即跳过）。
func readLines(path string, fn func(line []byte)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), lineScannerSize)
	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		fn(line)
	}
}

// cleanupDays 删除保留窗口之外的流水文件（启动时一次性）。
//
// 只删**严格命名**的 `<kind>@<id>@<YYYYMMDD>.jsonl` / `fail@<YYYYMMDD>.jsonl`；
// 快照 `snapshot@credit.json` 不带日期，天然不在候选内；body-trace 等调试产物也不碰。
func (l *Book) cleanupDays() {
	cutoff := time.Now().AddDate(0, 0, -keepDays).Format(dayLayout)
	ents, err := os.ReadDir(l.dir)
	if err != nil {
		return
	}
outer:
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		// 单文件流水：fail 归 core；tool 台账已归 agent-hook 所有（W3-95），core 不清理。
		for _, kind := range []string{fileFail} {
			if day, ok := parseDayFile(kind, name); ok {
				if day < cutoff {
					_ = os.Remove(filepath.Join(l.dir, name))
				}
				continue outer
			}
		}
		for _, kind := range []string{fileUsage, fileCredit} {
			if _, day, ok := parseChannelFile(kind, name); ok && day < cutoff {
				_ = os.Remove(filepath.Join(l.dir, name))
				break
			}
		}
	}
	l.noticeLegacyLayout()
}

// noticeLegacyLayout 旧布局（三层目目录 usage/<day>/<ch>.jsonl、按月单文件、
// 未平铺的 stats.jsonl）不再读取。
//
// 按 W3-58（ww3 未发布）不做迁移，但也不删——那是用户数据，删不删该由人决定；
// 这里只在联调时提示一行。已平铺文件命名以 `kind@` 开头，不会被误报。
func (l *Book) noticeLegacyLayout() {
	ents, err := os.ReadDir(l.dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() {
			fmt.Fprintf(os.Stderr, "[stat] 发现旧布局子目录 %s（已不再读取，可手工删除）\n", name)
			return
		}
		if strings.HasPrefix(name, "body-trace-") || name == "snapshot@credit.json" {
			continue // 调试产物与快照走自己的生命周期
		}
		if strings.Contains(name, sep) {
			continue // 已平铺文件
		}
		if strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".json") {
			fmt.Fprintf(os.Stderr, "[stat] 发现旧布局流水 %s（已不再读取，可手工删除）\n", name)
			return
		}
	}
}

// Close 兼容旧调用点：本实现不持有句柄，无操作。
func (l *Book) Close() {}

// flushLocked 兼容旧调用点：本实现无缓冲区，无操作。
func (l *Book) flushLocked() {}

// migrateLegacyDir 把旧目录名 `<data>/core/ledger` 整体搬到 `<data>/core/stat`（W3-40 术语统一）。
// 账本是唯一事实源，改名不能丢数据；目标已存在则不合并（只记一行，靠人工），
// 与插件数据根迁移（W3-39 preparePluginData）同一条纪律：绝不拿新数据盖旧账。
func migrateLegacyDir(dir string) {
	old := filepath.Join(filepath.Dir(filepath.Clean(dir)), "ledger")
	if filepath.Base(filepath.Clean(dir)) != "stat" {
		return // 非默认布局（测试临时目录等）不做猜路径的事
	}
	if _, err := os.Stat(old); err != nil {
		return
	}
	if _, err := os.Stat(dir); err == nil {
		fmt.Fprintf(os.Stderr, "[stat] 旧目录 %s 仍存在但 %s 已存在，需人工合并（本次不改动）\n", old, dir)
		return
	}
	if err := os.Rename(old, dir); err != nil { // Windows 跨盘/占用时退化：保持旧目录，照旧读写（不静默丢账）
		fmt.Fprintf(os.Stderr, "[stat] 旧目录迁移失败 %s -> %s: %v\n", old, dir, err)
	}
}

// parseTS 宽容解析 TS（RFC3339 或 Unix 秒）。
func parseTS(s string) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, true
	}
	var n int64
	if _, err := fmt.Sscanf(s, "%d", &n); err == nil && n > 0 {
		return time.Unix(n, 0), true
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil && n > 0 {
		return time.Unix(n, 0), true
	}
	return time.Time{}, false
}
