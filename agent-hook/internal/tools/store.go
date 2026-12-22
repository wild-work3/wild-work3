// Package tools 实现插件工具总线（W3-95：全部收束到 agent-hook）。
//
// 职责：工具开关、调用台账、工具文件目录、/tools/* HTTP 面、/tool_downloads/* 下载、
// request.prepare 工具声明注入。调用插件方法经 core 的内部回环 API（/internal/invoke）。
package tools

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// FilesDirName 工具文件根目录名（不是缓存/临时目录，W3-95 定案）。
const FilesDirName = "tool_files"

// switchesFile 工具开关持久化文件（<data>/agent-tools.json）。
const switchesFile = "agent-tools.json"

// Store 管理 agent-hook 拥有的工具状态（开关、台账、文件目录）。
type Store struct {
	DataDir string
	mu      sync.Mutex
}

// NewStore 构造。
func NewStore(dataDir string) *Store { return &Store{DataDir: dataDir} }

// FilesDir 工具文件根目录。
func (s *Store) FilesDir() string { return filepath.Join(s.DataDir, FilesDirName) }

// ---- 开关 ----

// loadSwitches 读开关表（文件不存在/坏 JSON → 空表）。
func (s *Store) loadSwitches() map[string]bool {
	out := map[string]bool{}
	b, err := os.ReadFile(filepath.Join(s.DataDir, switchesFile))
	if err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// Switches 返回开关表副本。
func (s *Store) Switches() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadSwitches()
}

// SetSwitch 写一个开关并落盘（tmp+rename）。
func (s *Store) SetSwitch(key string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.loadSwitches()
	m[key] = on
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(s.DataDir, switchesFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---- 台账 ----

// Record 一条工具调用台账（原样记录参数与结果，不脱敏；W3-95 定案）。
type Record struct {
	TS          string          `json:"ts"`
	PluginID    string          `json:"plugin_id"`
	ToolID      string          `json:"tool_id"`
	Command     string          `json:"command,omitempty"` // 工具 id（= --command 的值）
	OK          bool            `json:"ok"`
	Code        string          `json:"code,omitempty"`
	ErrKind     string          `json:"err_kind,omitempty"`
	Message     string          `json:"message,omitempty"`
	Params      json.RawMessage `json:"params,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
	OutputFiles []string        `json:"output_files,omitempty"`
	Stderr      string          `json:"stderr,omitempty"`
	DurationMs  int64           `json:"duration_ms,omitempty"`
	TimeMs      int64           `json:"time_ms,omitempty"`
	Source      string          `json:"source,omitempty"`
}

// AppendRecord 写一条台账到 <data>/stats/tool@<YYYYMMDD>.jsonl（每行 fsync）。
func (s *Store) AppendRecord(r Record) {
	if r.TS == "" {
		r.TS = time.Now().Format(time.RFC3339)
	}
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	dir := filepath.Join(s.DataDir, "stats")
	if os.MkdirAll(dir, 0o755) != nil {
		return
	}
	day := time.Now().Format("20060102")
	if t, err := time.Parse(time.RFC3339, r.TS); err == nil {
		day = t.Local().Format("20060102")
	}
	f, err := os.OpenFile(filepath.Join(dir, "tool@"+day+".jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
	_ = f.Sync()
}

// QueryRecords 读最近 days 天台账（最新在前，最多 limit 条）。
func (s *Store) QueryRecords(days, limit int) []Record {
	if days <= 0 {
		days = 7
	}
	cutoff := time.Now().AddDate(0, 0, -days).Format("20060102")
	dir := filepath.Join(s.DataDir, "stats")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if strings.HasPrefix(n, "tool@") && strings.HasSuffix(n, ".jsonl") {
			day := strings.TrimSuffix(strings.TrimPrefix(n, "tool@"), ".jsonl")
			if len(day) == 8 && day >= cutoff {
				names = append(names, n)
			}
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	var out []Record
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if strings.TrimSpace(lines[i]) == "" {
				continue
			}
			var r Record
			if json.Unmarshal([]byte(lines[i]), &r) != nil {
				continue
			}
			out = append(out, r)
			if limit > 0 && len(out) >= limit {
				return out
			}
		}
	}
	return out
}

// Summary 台账聚合。
type Summary struct {
	Days     int        `json:"days"`
	Total    int        `json:"total"`
	OK       int        `json:"ok"`
	Failed   int        `json:"failed"`
	AvgMs    int64      `json:"avg_ms"`
	ByTool   []ToolStat `json:"by_tool"`
	ByPlugin []ToolStat `json:"by_plugin"`
}

// ToolStat 单工具/单插件统计。
type ToolStat struct {
	PluginID string `json:"plugin_id"`
	ToolID   string `json:"tool_id,omitempty"`
	Total    int    `json:"total"`
	OK       int    `json:"ok"`
	Failed   int    `json:"failed"`
	AvgMs    int64  `json:"avg_ms"`
	LastTS   string `json:"last_ts,omitempty"`
}

// Summarize 聚合最近 days 天台账。
func (s *Store) Summarize(days int) Summary {
	if days <= 0 {
		days = 7
	}
	recs := s.QueryRecords(days, 0)
	sum := Summary{Days: days, Total: len(recs)}
	type acc struct {
		total, ok, failed int
		ms                int64
		last              string
	}
	byTool := map[string]*acc{}
	byPlug := map[string]*acc{}
	bump := func(m map[string]*acc, k string, r Record) {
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
	for _, r := range recs {
		if r.OK {
			sum.OK++
		} else {
			sum.Failed++
		}
		sum.AvgMs += r.TimeMs
		bump(byTool, r.PluginID+"/"+r.ToolID, r)
		bump(byPlug, r.PluginID, r)
	}
	if sum.Total > 0 {
		sum.AvgMs /= int64(sum.Total)
	}
	toList := func(m map[string]*acc, split bool) []ToolStat {
		out := make([]ToolStat, 0, len(m))
		for k, a := range m {
			st := ToolStat{Total: a.total, OK: a.ok, Failed: a.failed, LastTS: a.last}
			if a.total > 0 {
				st.AvgMs = a.ms / int64(a.total)
			}
			if split {
				if i := strings.Index(k, "/"); i >= 0 {
					st.PluginID, st.ToolID = k[:i], k[i+1:]
				} else {
					st.PluginID = k
				}
			} else {
				st.PluginID = k
			}
			out = append(out, st)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Total != out[j].Total {
				return out[i].Total > out[j].Total
			}
			if out[i].PluginID != out[j].PluginID {
				return out[i].PluginID < out[j].PluginID
			}
			return out[i].ToolID < out[j].ToolID
		})
		return out
	}
	sum.ByTool = toList(byTool, true)
	sum.ByPlugin = toList(byPlug, false)
	return sum
}

// ---- 文件目录 ----

// NewInvocationID 生成一次工具调用的随机目录名。
func NewInvocationID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// StorageInfo 工具文件目录占用统计。
type StorageInfo struct {
	Path     string `json:"path"`
	Files    int    `json:"files"`
	Bytes    int64  `json:"bytes"`
	OldFiles int    `json:"old_files"` // mtime 超过 1 天的文件数
	OldBytes int64  `json:"old_bytes"`
}

// Storage 统计工具文件目录占用。
func (s *Store) Storage() StorageInfo {
	root := s.FilesDir()
	info := StorageInfo{Path: root}
	cutoff := time.Now().Add(-24 * time.Hour)
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi == nil || fi.IsDir() {
			return nil
		}
		info.Files++
		info.Bytes += fi.Size()
		if fi.ModTime().Before(cutoff) {
			info.OldFiles++
			info.OldBytes += fi.Size()
		}
		return nil
	})
	return info
}

// CleanOld 删除 mtime 超过 1 天的文件，并清理空目录（W3-95 定案：手动一键清理）。
func (s *Store) CleanOld() (removed int, bytes int64) {
	root := s.FilesDir()
	cutoff := time.Now().Add(-24 * time.Hour)
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi == nil || fi.IsDir() {
			return nil
		}
		if fi.ModTime().Before(cutoff) {
			if os.Remove(p) == nil {
				removed++
				bytes += fi.Size()
			}
		}
		return nil
	})
	// 自底向上删空目录（只删 root 之下）。
	var dirs []string
	_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi != nil && fi.IsDir() && p != root {
			dirs = append(dirs, p)
		}
		return nil
	})
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, d := range dirs {
		_ = os.Remove(d) // 非空会失败，保留
	}
	return removed, bytes
}
