package stat

// dayfile.go 单目录平铺的流水命名（W3-58，取代 W3-46 的「前缀/日期/渠道」三层目录）。
//
//	<stat>/usage@<channel_id>@<YYYYMMDD>.jsonl   每行省略 channel_id，含 account_uid
//	<stat>/credit@<channel_id>@<YYYYMMDD>.jsonl
//	<stat>/fail@<YYYYMMDD>.jsonl                全部失败（含无法归渠道的），行内带 channel_id
//	<stat>/snapshot@credit.json                 积分差分快照（跨日状态，刻意不带日期）
//
// 为什么改成单目录（W3-58，用户「各类统计均平铺，靠文件名前缀与日期区分」）：
//   - 与共享的 data/stats/ 一致：目录本身不再表达任何维度，全部信息在文件名里；
//   - 「看某天全渠道」「看某渠道 N 天」都只是按文件名筛选，不再逐日 readdir；
//   - 渠道改名 = 一次 rename(2)（同一日期后缀下换个 ID 前缀），不再逐日循环。
//
// 解析规则（必须两端定位、中间整段）：
//   - 渠道 ID 的合法字符集含 `-` 与 `_`（api.go 的 channelIDPattern），**绝不能按分隔符切**；
//   - 先认固定类型前缀（usage/credit/fail），再从右剥掉 `@<8位日期>.jsonl`，
//     剩下整段就是渠道 ID（fail 没有渠道段）。
//
// 本文件只放路径/命名/日期这些「布局」层面的工具；写入与查询在 stat.go，
// 改名迁移在 rename.go。

import (
	"path/filepath"
	"strings"
	"time"
)

// dayLayout 是文件名里的日期后缀格式（与旧布局一致，不换格式以免历史数据看起来像另一种文件）。
const dayLayout = "20060102"

// sep 是文件名分隔符。`@` 不在渠道 ID 字符集内，且三平台文件名均合法。
const sep = "@"

// dayFile 拼一个平铺流水文件名：<kind>@[<id>@]<YYYYMMDD><ext>。
//
// id 为空时不附加渠道段（仅 fail 会这样用）。
func (l *Book) dayFile(kind string, t time.Time, id, ext string) string {
	name := kind
	if id != "" {
		name += sep + id
	}
	name += sep + t.Format(dayLayout) + ext
	return filepath.Join(l.dir, name)
}

// usageFile / creditFile 某天某渠道的流水文件；channel 为空时用 unknownChannel 占位
// （占位值必须不可能与真实渠道 ID 撞：channelIDPattern 不允许 `@`）。
func (l *Book) usageFile(t time.Time, channel string) string {
	return l.dayFile(fileUsage, t, orUnknown(channel), ".jsonl")
}
func (l *Book) creditFile(t time.Time, channel string) string {
	return l.dayFile(fileCredit, t, orUnknown(channel), ".jsonl")
}

// failFile 某天的失败日志文件（单文件，渠道在行内）。
func (l *Book) failFile(t time.Time) string { return l.dayFile(fileFail, t, "", ".jsonl") }

// toolFile 某天的工具调用台账（单文件，插件/工具在行内）。
func (l *Book) toolFile(t time.Time) string { return l.dayFile(fileTool, t, "", ".jsonl") }

// orUnknown 空渠道归一成占位值。
func orUnknown(ch string) string {
	if ch == "" {
		return unknownChannel
	}
	return ch
}

// daysInRange 枚举 [from 当天, now] 的每一天（本地时区，含端点）。
//
// 逐日枚举而不是「起点 +N 天步进」：后者曾因 DST/取整漏掉一天（旧版按月分段
// 的同类 bug 也是「枚举写错」）。
func daysInRange(from, now time.Time) []string {
	var out []string
	for d := dayStart(from); !d.After(now); d = d.AddDate(0, 0, 1) {
		out = append(out, d.Format(dayLayout))
	}
	return out
}

// isDay 判断字符串是不是合法的 8 位日期（只做字符与长度检查，不校验日历合法性——
// 文件名是我们自己生成的，日历合法性由 time.Format 保证）。
func isDay(s string) bool {
	if len(s) != 8 {
		return false
	}
	for i := 0; i < 8; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// parseChannelFile 解析 `usage@<id>@<YYYYMMDD>.jsonl` 形式的文件名。
//
// 返回 (id, day, ok)。**从右剥日期、中间整段作为 id**，故渠道 ID 含 `@` 以外任何字符都安全。
func parseChannelFile(kind, name string) (string, string, bool) {
	rest, ok := strings.CutPrefix(name, kind+sep)
	if !ok {
		return "", "", false
	}
	rest, ok = strings.CutSuffix(rest, ".jsonl")
	if !ok {
		return "", "", false
	}
	i := strings.LastIndex(rest, sep)
	if i < 0 {
		return "", "", false
	}
	id, day := rest[:i], rest[i+len(sep):]
	if id == "" || !isDay(day) {
		return "", "", false
	}
	return id, day, true
}

// parseDayFile 解析 `fail@<YYYYMMDD>.jsonl`（无渠道段）。
func parseDayFile(kind, name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, kind+sep)
	if !ok {
		return "", false
	}
	rest, ok = strings.CutSuffix(rest, ".jsonl")
	if !ok || !isDay(rest) {
		return "", false
	}
	return rest, true
}
