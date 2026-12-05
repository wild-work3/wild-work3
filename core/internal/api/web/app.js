// wild-work3 Web UI —— 对接 gateway（/core/* 业务、/gw/* 管理）
const $$ = (sel) => document.querySelector(sel);
const $$all = (sel) => Array.from(document.querySelectorAll(sel));

// 统一 fetch 封装；401 统一拉起管理面板登录（gateway 管理鉴权）
async function api(path, opts = {}) {
  const r = await fetch(path, {
    headers: { 'Content-Type': 'application/json' },
    credentials: 'same-origin',
    ...opts,
  });
  if (r.status === 401) { showAdminLogin(); throw new Error('需要管理口令'); }
  const data = await r.json().catch(() => ({}));
  if (!r.ok) { throw new Error(data.error || path + ' 请求失败'); }
  return data;
}

// safe 包住后台加载：失败只弹 toast，不让 Promise rejection 变成页面级报错。
function safe(p) { if (p && typeof p.catch === 'function') p.catch((e) => toast(e.message, 'err')); return p; }

// ---------- 轻提示 / 确认 / 信息框（替代原生 alert/confirm） ----------
function toast(msg, kind = '') {
  const wrap = $$('#toast');
  if (!wrap) return;
  const el = document.createElement('div');
  el.className = 'toast ' + kind;
  el.textContent = msg;
  wrap.appendChild(el);
  setTimeout(() => { el.style.transition = 'opacity .3s'; el.style.opacity = '0'; setTimeout(() => el.remove(), 320); }, 2600);
}

// confirmBox 返回 Promise<boolean>
function confirmBox(title, msg) {
  return new Promise((resolve) => {
    const ov = $$('#confirmOverlay'), ok = $$('#confirmOk'), cancel = $$('#confirmCancel');
    $$('#confirmTitle').textContent = title || '确认';
    $$('#confirmBody').innerHTML = msg || '';
    cancel.classList.remove('hidden');
    ok.classList.remove('hidden');
    ov.classList.remove('hidden');
    const done = (v) => {
      ov.classList.add('hidden');
      ok.removeEventListener('click', onOk); cancel.removeEventListener('click', onCancel);
      resolve(v);
    };
    const onOk = () => done(true), onCancel = () => done(false);
    ok.addEventListener('click', onOk); cancel.addEventListener('click', onCancel);
  });
}

// infoBox 仅展示信息（只有「确定」）
function infoBox(title, html) {
  return new Promise((resolve) => {
    const ov = $$('#confirmOverlay'), ok = $$('#confirmOk'), cancel = $$('#confirmCancel');
    $$('#confirmTitle').textContent = title || '信息';
    $$('#confirmBody').innerHTML = html || '';
    cancel.classList.add('hidden');
    ov.classList.remove('hidden');
    const onOk = () => { ov.classList.add('hidden'); ok.removeEventListener('click', onOk); resolve(); };
    ok.addEventListener('click', onOk);
  });
}

// 格式化
const fmt = {
  num: (n) => (n == null ? '—' : Number(n).toLocaleString('zh-CN')),
  int: (n) => (n == null ? '—' : Math.round(n).toLocaleString('zh-CN')),
  // 费率表的单价（¥/k tokens）保留货币符号；积分（credits）一律不用 ¥，避免误导（见 creditText）
  yuan: (n) => (n == null ? '—' : '¥ ' + Number(n).toFixed(1)),
};
// 积分文案（旧版 creditsText 同口径）：不带 ¥，直接数字 +「可用积分」；token 计量渠道标注 tokens。
function creditText(a) {
  if (a.unit === 'token') return `<span class="credit-num">${fmt.int(a.credits)}</span><span class="credit-unit">tokens</span>`;
  return `<span class="credit-num">${fmt.num(a.credits)}</span><span class="credit-unit">可用积分</span>`;
}

// esc 转义 HTML 文本（插件/上游下发的内容一律经它才拼进 innerHTML）。
function esc(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, (c) =>
    ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

// ---------- 统一单色线性图标（feather 风格，currentColor 描边） ----------
// 全站图标只用这一套 SVG，不用 emoji，避免多种图标风格混用。
const SVG_PATHS = {
  plug: '<path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/><polyline points="3.27 6.96 12 12.01 20.73 6.96"/><line x1="12" y1="22.08" x2="12" y2="12"/>',
  shield: '<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/>',
  cpu: '<rect x="4" y="4" width="16" height="16" rx="2"/><rect x="9" y="9" width="6" height="6"/><line x1="9" y1="1" x2="9" y2="4"/><line x1="15" y1="1" x2="15" y2="4"/><line x1="9" y1="20" x2="9" y2="23"/><line x1="15" y1="20" x2="15" y2="23"/><line x1="20" y1="9" x2="23" y2="9"/><line x1="20" y1="14" x2="23" y2="14"/><line x1="1" y1="9" x2="4" y2="9"/><line x1="1" y1="14" x2="4" y2="14"/>',
  warn: '<path d="M10.29 3.86L1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/>',
  external: '<path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/><polyline points="15 3 21 3 21 9"/><line x1="10" y1="14" x2="21" y2="3"/>',
  image: '<rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="8.5" cy="8.5" r="1.5"/><polyline points="21 15 16 10 5 21"/>',
  brain: '<path d="M9.5 2A2.5 2.5 0 0 1 12 4.5v15a2.5 2.5 0 0 1-4.96.44 2.5 2.5 0 0 1-2.96-3.08 3 3 0 0 1-.34-5.58 2.5 2.5 0 0 1 1.32-4.24 2.5 2.5 0 0 1 4.44-1.04z"/><path d="M14.5 2A2.5 2.5 0 0 0 12 4.5v15a2.5 2.5 0 0 0 4.96.44 2.5 2.5 0 0 0 2.96-3.08 3 3 0 0 0 .34-5.58 2.5 2.5 0 0 0-1.32-4.24 2.5 2.5 0 0 0-4.44-1.04z"/>',
  wrench: '<path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z"/>',
};
function svgIcon(name, size = 16) {
  return `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${SVG_PATHS[name] || ''}</svg>`;
}

// ---------- 折线图（echarts，暂引 CDN；后续再优化体积）--------------
// makeChart 懒建 echarts 实例（旧版同款）；CDN 不可达时在容器里显示提示并返回 null。
let usageChart = null;   // 用量页：折线+饼图复合图（单 canvas，共用图例）
let creditChart = null;  // 积分消耗折线图（echarts 实例）
function makeChart(box, existing) {
  if (typeof echarts === "undefined") {
    box.textContent = "图表库加载失败（CDN 不可达），表格不受影响";
    return null;
  }
  return existing || echarts.init(box);
}
// lineOpts 生成 echarts option：多线 + 平滑 + 空值断点 + 悬浮 tooltip（旧版 renderUsageChart 同口径）。
// data: {labels:[...], series:[{name,color,values:[v|null]}]}
function lineOpts(data) {
  const labels = data.labels || [];
  const series = (data.series || []).map((s) => ({
    name: s.name, type: "line", smooth: true,
    itemStyle: { color: s.color }, lineStyle: { color: s.color },
    connectNulls: false,
    data: labels.map((d, i) => s.values[i] == null ? null : s.values[i]),
  }));
  return {
    // 无值时刻不弹悬浮（避免空白刷屏）；有数据时按该时刻从大到小排序（主力在前）
    tooltip: {
      trigger: "axis",
      formatter: (params) => {
        const list = params.filter((p) => p.value != null && p.value > 0).sort((a, b) => b.value - a.value);
        if (!list.length) return "";
        const head = `<div style="font-weight:600;margin-bottom:4px">${esc(params[0].axisValue)}</div>`;
        return head + list.map((p) => `<div>${p.marker}${esc(p.seriesName)}：${fmtTokensFull(p.value)}</div>`).join("");
      },
    },
    legend: { type: "scroll", data: series.map((s) => s.name) },
    grid: { left: 8, right: 20, top: 36, bottom: 28, containLabel: true },
    xAxis: { type: "category", data: labels },
    yAxis: { type: "value", axisLabel: { formatter: (v) => fmtCompact(v) } },
    series,
  };
}
// fmtCompact 紧凑数字（Y 轴刻度）：1234567 → 1.23M，123456 → 123K，1234 → 1.2K
function fmtCompact(v) {
  if (v == null) return '—';
  if (v >= 1000000) return (v / 1000000).toFixed(2).replace(/.?0+$/, '') + 'M';
  if (v >= 1000) return (v / 1000).toFixed(1).replace(/.?0+$/, '') + 'K';
  return String(Math.round(v));
}
// fmtTokensFull 完整 token 数（tooltip 用）：1234567 → 1,234,567
function fmtTokensFull(v) {
  return Number(v == null ? 0 : v).toLocaleString('zh-CN');
}
// shortUid 账号标识缩短（旧版 shortUid 同口径）：去渠道前缀与 @渠道 后缀，长则截断
function shortUid(uid) {
  let s = String(uid || '');
  const at = s.indexOf('@');
  if (at > 0) s = s.slice(0, at);
  if (s.length > 18) s = s.slice(0, 16) + '…';
  return s;
}
// usageChartsOption 折线+饼图复合 option：折线占左侧约 66%，饼图居右约 30%，共用图例。
// lineSeries: [{name,color,values}]；pieData: [{name,value,itemStyle}]。
function usageChartsOption(labels, lineSeries, pieData) {
  const opt = lineOpts({ labels, series: lineSeries });
  opt.grid.right = '32%'; // 给右侧饼图让位
  opt.series = opt.series.concat([{
    name: '渠道占比', type: 'pie',
    center: ['81%', '58%'], radius: '72%',
    data: pieData,
    label: { formatter: '{d}%' }, // 只标百分比，避免渠道名挢
    tooltip: { trigger: 'item' }, // 饼图用 item 触发（axis 对饼不生效）
  }]);
  // 混合 tooltip：折线（axis 数组）与饼图（item 单对象）共用一个 formatter
  opt.tooltip.formatter = (params) => {
    const arr = Array.isArray(params) ? params : [params];
    const list = arr.filter((p) => p.value != null && p.value > 0).sort((a, b) => (b.value || 0) - (a.value || 0));
    if (!list.length) return '';
    const head = `<div style="font-weight:600;margin-bottom:4px">${esc(list[0].axisValue || list[0].name)}</div>`;
    return head + list.map((p) => {
      const isPie = p.seriesName === '渠道占比';
      const name = isPie ? p.name : p.seriesName;
      const pct = isPie && p.percent != null ? `（${p.percent}%）` : '';
      return `<div>${p.marker}${esc(name)}：${fmtTokensFull(p.value)}${pct}</div>`;
    }).join('');
  };
  return opt;
}
// renderCreditChart 积分消耗折线图（旧版 renderCreditChart 同口径）：按时段聚合各账号 spend，
// 只画消耗总量前 10 的账号；单日窗口按小时分桶，多日按天。数据来自 /core/credits 原始条目。
function renderCreditChart(rows) {
  const box = $$('#creditChart');
  creditChart = makeChart(box, creditChart);
  if (!creditChart) return;
  const single = state.days === 1; // 今日/昨日按小时分桶（旧版 usageAxisKeys 口径）
  const keyOf = (ts) => single ? (ts || '').slice(11, 13) + ':00' : (ts || '').slice(5, 10);
  const keys = [];
  if (single) { for (let h = 0; h < 24; h++) keys.push(String(h).padStart(2, '0') + ':00'); }
  else { for (let i = state.offset + state.days - 1; i >= state.offset; i--) { const d = new Date(); d.setDate(d.getDate() - i); keys.push(`${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`); } }
  const keySet = {}; keys.forEach((k) => (keySet[k] = true));
  const byAcct = {}, totals = {}, nameCh = {};
  for (const e of rows || []) {
    if (e.kind !== 'spend') continue; // 只画消耗（不含入项/过期）
    const k = keyOf(e.ts);
    if (!keySet[k]) continue; // 窗口外不建桶
    (byAcct[e.uid] ||= {})[k] = (byAcct[e.uid][k] || 0) + -e.amount;
    totals[e.uid] = (totals[e.uid] || 0) + -e.amount;
    nameCh[e.uid] = e.channel;
  }
  const top10 = Object.keys(totals).sort((a, b) => totals[b] - totals[a]).filter((uid) => totals[uid] > 0).slice(0, 10);
  const PALETTE = ['#6366f1', '#f59e0b', '#10b981', '#ef4444', '#8b5cf6', '#06b6d4', '#ec4899', '#84cc16', '#f97316', '#14b8a6'];
  if (!top10.length) { box.innerHTML = '<div class="lc-empty">暂无积分消耗记录</div>'; creditChart.dispose(); creditChart = null; return; }
  creditChart.setOption({
    tooltip: { trigger: 'axis', valueFormatter: (v) => Number(v).toLocaleString('zh-CN') },
    legend: { type: 'scroll', data: top10.map((uid) => shortUid(uid)) },
    grid: { left: 8, right: 20, top: 36, bottom: 28, containLabel: true },
    xAxis: { type: 'category', data: keys },
    yAxis: { type: 'value' },
    series: top10.map((uid, i) => ({
      name: shortUid(uid), type: 'line', smooth: true,
      itemStyle: { color: PALETTE[i % PALETTE.length] }, lineStyle: { color: PALETTE[i % PALETTE.length] },
      connectNulls: false,
      data: keys.map((k) => (byAcct[uid][k] > 0 ? byAcct[uid][k] : null)),
    })),
  }, true);
  creditChart.resize();
}
// 渠道调色板：旧版 dev 同源（贴合各品牌官方色，色相环拉开距离）。
// key = chClass() 短类名（渠道 ID 首段或 CH_CLASS 映射），按钮/头像/徽章/汇总条共用。
const CH_COLORS = {
  wb: '#2563eb', wbai: '#0f766e', trae: '#047857', traecode: '#0284c7',
  qoder: '#db2777', qodercn: '#c026d3', qodercom: '#7e22ce', qwenwork: '#4f46e5',
  glm: '#1e3a8a', monkeycode: '#4d7c0f', raccoon: '#8e6bf2', loomy: '#b45309',
  officeace: '#dc2626', oczen: '#475569', cline: '#15803d', custom: '#6366f1',
  kilo: '#164e63', minimax: '#c2410c', lobsterai: '#e11d48', zcode: '#581c87',
  gemini: '#88117c', codearts: '#991b1b', hook: '#FAAD14',
};
const CH_CLASS = { workbuddy: 'wb', workbuddyai: 'wbai', traework: 'trae', 'custom-api': 'custom' };
function chClass(id) {
  if (id === 'billion' || id.includes('hook')) return 'hook';
  const key = id.split('-')[0];
  return CH_CLASS[id] || CH_CLASS[key] || (key in CH_COLORS ? key : 'custom');
}

// 自定义模型（multi_channels 插件）的实例配色：按实例序号黄金角取色，
// 多个 Provider 不会全共用一个绿（与旧版 customChannelColor 同口径，W3-44）。
const GOLDEN_ANGLE = 137.508;
const _chColorCache = {};
function hslToHex(h, s, l) {
  const f = (n) => {
    const k = (n + h / 30) % 12;
    const a = (s / 100) * Math.min(l / 100, 1 - l / 100);
    const c = l / 100 - a * Math.max(-1, Math.min(k - 3, Math.min(9 - k, 1)));
    return Math.round(c * 255).toString(16).padStart(2, '0');
  };
  return `#${f(0)}${f(8)}${f(4)}`;
}
function relLuminance(hex) {
  const v = [1, 3, 5].map((i) => parseInt(hex.substr(i, 2), 16) / 255)
    .map((c) => (c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4)));
  return 0.2126 * v[0] + 0.7152 * v[1] + 0.0722 * v[2];
}
function providerColor(id) {
  const arr = state.providerIds;
  const idx = arr.indexOf(id) < 0 ? arr.length : arr.indexOf(id);
  const ck = `${id}#${idx}`;
  if (_chColorCache[ck]) return _chColorCache[ck];
  const hue = (idx * GOLDEN_ANGLE) % 360;
  // 明度从 42% 逐级下压，直到白字对比 ≥ 4.5（黄/绿最亮，要压到 28% 左右）
  let hex = hslToHex(hue, 78, 42);
  for (let l = 42; l >= 22; l--) {
    hex = hslToHex(hue, 78, l);
    if (1.05 / (relLuminance(hex) + 0.05) >= 4.5) break;
  }
  return (_chColorCache[ck] = hex);
}
// 渠道展示名 / 自定义模型实例集 / 插件 config_schema，都在 loadChannelButtons() 里刷新。
let state = { selectedChannel: 'all', days: 7, offset: 0, channelNames: {}, providerIds: [], pluginSchema: {} };

// isProvider：该渠道实例属于某个「实例由用户自建」的插件（实例 ID 就是模型命名空间前缀）。
function isProvider(id) { return state.providerIds.includes(id); }
function chColor(id) { return isProvider(id) ? providerColor(id) : (CH_COLORS[chClass(id)] || CH_COLORS.custom); }

function avatar(channelId, name) {
  return `<span class="ch-avatar" style="background:${chColor(channelId)}">${(name || '?').slice(0, 1)}</span>`;
}
function chName(id) { return state.channelNames[id] || id; }

// ---------- 顶栏 ----------
// 监听地址/API Key/自启属 gateway（安全与生命周期）；渠道信息属 core。
async function loadTopbar() {
  const g = await api('/gw/state');
  const v = await api('/gw/version');
  state.gw = g;
  $$('#ver').textContent = 'v' + v.gateway;
  const coreVer = v.core ? ` · core v${v.core}` : '';
  $$('#serverLine').textContent = `本地服务${coreVer} · IPC v${v.protocol}`;
  $$('#apiAddr .val').textContent = `http://${g.listen || '127.0.0.1:7863'}/v1`;
  $$('#apiKeyDisplay .val').textContent = g.api_key || '(未设置)';
}

// ---------- tabs ----------
function switchTab(name) {
  $$all('.mtab').forEach((b) => b.classList.toggle('active', b.dataset.mtab === name));
  $$all('.mtab-body').forEach((b) => b.classList.toggle('hidden', b.id !== 'mtab' + name[0].toUpperCase() + name.slice(1)));
  if (name === 'accounts') safe(loadChannelButtons());
  if (name === 'usage') safe(loadUsage());
  if (name === 'stats') safe(loadStats());
  if (name === 'fees') safe(loadFees());
  if (name === 'plugins') safe(loadStore());
}
$$all('.mtab').forEach((b) => b.addEventListener('click', () => switchTab(b.dataset.mtab)));

// hash 路由：iframe 以 /core/ui/index.html#usage 打开时，进入对应 tab（父宿主拆分配置/业务页面用）。
// 支持 #accounts / #usage / #stats / #models / #plugins / #settings。
function routeFromHash() {
  const h = (location.hash || '').replace('#', '');
  if (h === 'settings') {
    if (window.self !== window.top) document.documentElement.classList.add('settings-view');
    $$('#btnSettings').click(); return;
  }
  document.documentElement.classList.remove('settings-view');
  $$('#settingsOverlay').classList.add('hidden');
  if (h && ['accounts', 'usage', 'stats', 'fees', 'models', 'plugins'].includes(h)) {
    const name = h === 'models' ? 'fees' : h;
    switchTab(name);
  }
}
window.addEventListener('hashchange', routeFromHash);

// ---------- Tab: 账号管理 ----------
let accounts = [];
// 「显示异常账号」开关（旧版 localStorage['acct-show-na']）：默认隐藏
// 冷却中 / 已停用 / 无额度的账号，避免一堆死号占满面板。
const SHOW_NA_KEY = 'ww3.acct-show-na';
let showNa = localStorage.getItem(SHOW_NA_KEY) === '1';
// 与旧版一致：渠道按展示名字节序排序，自定义模型（Provider 实例）始终放最后。
function chOrder(a, b) {
  const x = chName(a), y = chName(b);
  // 沿用旧版 R142：UTF-8 字节顺序（ASCII 名先于中文），自定义模型固定最后。
  return Number(isProvider(a)) - Number(isProvider(b)) || (x < y ? -1 : x > y ? 1 : 0);
}

function renderAccounts() {
  const list = $$('#acctList');
  const byCh = {};
  accounts.forEach((a) => (byCh[a.channel] = byCh[a.channel] || []).push(a));
  // 渠道汇总 chips（旧版 cs-chip 同构）：渠道名 + 账号数 + 可用积分/token 合计；
  // 点击按渠道筛选下方卡片，再次点击取消；筛选中在末尾出「全部」重置项。
  const cs = $$('#creditSummary');
  const entries = Object.entries(byCh).sort((a, b) => chOrder(a[0], b[0]));
  if (entries.length === 0) { cs.classList.add('hidden'); }
  else {
    cs.classList.remove('hidden');
    cs.innerHTML = `<span class="cs-title">积分汇总</span>` + entries.map(([ch, accts]) => {
      const creditSum = accts.filter((a) => a.unit !== 'token').reduce((s, a) => s + (a.credits || 0), 0);
      const tokenSum = accts.filter((a) => a.unit === 'token').reduce((s, a) => s + (a.credits || 0), 0);
      let body = '';
      if (accts.some((a) => a.unit !== 'token')) body += `<span class="cs-num">${fmt.num(creditSum)}</span><span class="cs-n">积分</span>`;
      if (accts.some((a) => a.unit === 'token')) body += `<span class="cs-num">${fmt.num(tokenSum)}</span><span class="cs-tok" title="本渠道额度以 token 计量，不计入积分合计">tokens</span>`;
      const on = acctFilter === ch ? ' on' : '';
      return `<span class="cs-chip clickable${on}" data-wg="${esc(ch)}" role="button" tabindex="0" title="点击筛选该渠道账号，再次点击取消">`
        + `<b style="color:${chColor(ch)}">${esc(chName(ch))}</b><span class="cs-n">${accts.length}号</span>${body}</span>`;
    }).join('')
      + (acctFilter ? `<span class="cs-chip clickable cs-all" data-wg="" role="button" tabindex="0" title="显示全部账号"><span class="cs-n">全部</span></span>` : '');
  }
  // 「异常账号」判定：冷却中 / 已停用 / 额度耗尽（与后端 unusable 语义一致）
  const unusable = (a) => !!(a.cooling || a.disabled || a.unusable);
  const hidden = showNa ? 0 : accounts.filter(unusable).length;
  const vis = accounts.filter((a) => (showNa || !unusable(a)) && (!acctFilter || a.channel === acctFilter));
  if (vis.length === 0) {
    $$('#acctEmpty').classList.remove('hidden');
    $$('#acctEmpty').textContent = hidden > 0
      ? `已隐藏 ${hidden} 个异常账号（勾选「显示异常账号」查看）`
      : (acctFilter ? '该渠道暂无可显示账号' : '还没有账号，点击上方渠道按钮添加');
    list.innerHTML = '';
    list.classList.remove('list-mode');
    return;
  }
  $$('#acctEmpty').classList.add('hidden');
  const ordered = accountList(vis);          // 按渠道排序后混排（卡片与列表共用同一份顺序）
  const listMode = acctView === 'list';
  list.classList.toggle('list-mode', listMode);
  list.innerHTML = listMode ? accountTableHtml(ordered) : ordered.map(accountCard).join('');
}
// acctFilter 账号筛选状态（旧版同名）：null = 全部；否则为渠道 ID。汇总条 chip 点击筛选。
let acctFilter = null;

// acctView 账号页视图模式："card"（默认，两列卡片网格）| "list"（单表，一行一个账号）。
// 偏好只存 localStorage（与 showNa 同款「直读写 + 失败静默」），非法值一律回退卡片。
const ACCT_VIEW_KEY = 'ww3.acct-view';
let acctView = localStorage.getItem(ACCT_VIEW_KEY) === 'list' ? 'list' : 'card';
function syncAcctViewSeg() {
  $$all('#acctViewSeg .seg-btn').forEach((b) => b.classList.toggle('active', b.dataset.view === acctView));
}
function setAcctView(v) {
  acctView = v === 'list' ? 'list' : 'card';
  localStorage.setItem(ACCT_VIEW_KEY, acctView);
  syncAcctViewSeg();
  renderAccounts();
}
$$('#acctViewSeg').addEventListener('click', (e) => {
  const b = e.target.closest('.seg-btn');
  if (b) setAcctView(b.dataset.view);
});

// accountList 可见账号按渠道**排序后混排**（不分组）：渠道序 chOrder（显示名字节序、自定义垫底），
// 同渠道内保持后端下发原序。卡片与列表两种视图共用这一份顺序，避免两处各排一遍。
function accountList(vis) {
  const chs = Array.from(new Set(vis.map((a) => a.channel))).sort(chOrder);
  return chs.flatMap((ch) => vis.filter((a) => a.channel === ch));
}
$$('#creditSummary').addEventListener('click', (e) => {
  const chip = e.target.closest('.cs-chip.clickable');
  if (!chip) return;
  const wg = chip.dataset.wg || null;
  acctFilter = acctFilter === wg ? null : wg; // 再次点击同一 chip 取消筛选
  renderAccounts();
});

// chBadge 渠道徽标（列表视图平台列专用）：徽标自带渠道名，格内不再重复显示名。
// 底色与头像/按钮/汇总条同源 chColor()，保证「同一渠道同一色」只有一处推导。
function chBadge(id) {
  return `<span class="tooltip-badge ch-badge" style="background:${chColor(id)};border-color:${chColor(id)};color:#fff">${esc(chName(id))}</span>`;
}

// accountParts 单个账号在**两种视图下共用**的展示片段（名称 / 状态徽标 / 操作按钮）。
// 卡片与列表行必须都消费它：两处各推导一遍徽标/按钮，必然出现「卡片有的列表里悄悄丢了」这类漂移。
function accountParts(a) {
  const badges = [];
  if (a.stale) badges.push('<span class="tooltip-badge warn" title="登录态待刷新（待刷新账号余额不当真）">待刷新</span>');
  if (a.cooling) badges.push(`<span class="tooltip-badge danger" title="冷却中：选号会跳过该账号">冷却至 ${a.until || ''}</span>`);
  if (a.disabled) badges.push('<span class="tooltip-badge" title="已停用：选号会跳过">已停用</span>');
  if (a.expiring > 0) badges.push('<span class="tooltip-badge">将到期</span>');
  // 图标操作（旧版 icon-op 同构）：刷新 ↻ / 签到 ✓ / 停用 ⏸（启用 ▶）/ 删除 ✕；
  // 明细不再单独按钮：点积分数字看额度明细（旧版点余额看明细同交互）。
  const ops = `<span class="acct-ops">
        <span class="icon-op" title="刷新积分" data-acc="${esc(a.uid)}" data-act="refresh">↻</span>
        <span class="icon-op" title="签到" data-acc="${esc(a.uid)}" data-act="checkin">✓</span>
        <span class="icon-op ${a.disabled ? '' : 'warn'}" title="${a.disabled ? '启用' : '停用'}" data-acc="${esc(a.uid)}" data-act="disable">${a.disabled ? '▶' : '⏸'}</span>
        <span class="icon-op danger" title="删除账号（凭据文件与统计保留）" data-acc="${esc(a.uid)}" data-act="remove">✕</span>
      </span>`;
  const nameHtml = `<span class="nick" title="点击修改显示名" data-rename="${esc(a.uid)}" data-name="${(a.nickname || '').replace(/"/g, '&quot;')}">${esc(a.nickname || '')}</span>`;
  return { ops, nameHtml, tags: badges.join(''), disabled: Boolean(a.disabled), cooling: Boolean(a.cooling) };
}

function accountCard(a) {
  const p = accountParts(a);
  const expiring = a.expiring > 0 ? ` <span class="credit-expiring">(临期${a.unit === 'token' ? fmt.int(a.expiring) : fmt.num(a.expiring)})</span>` : '';
  return `
    <div class="acct-card${p.disabled ? ' disabled' : ''}${p.cooling ? ' cooling' : ''}">
      <div class="acct-head">${avatar(a.channel, a.nickname)}
        ${p.nameHtml}
        <span class="tooltip-badge">${esc(a.channel)}</span>
        ${p.ops}
      </div>
      <div class="credits clickable" data-acc="${esc(a.uid)}" data-act="detail" title="点击查看额度明细">${creditText(a)}${expiring}</div>
      <div class="acct-sub">
        <span>到期额度 ${a.expiring > 0 ? fmt.num(a.expiring) + (a.unit === 'token' ? ' tokens' : ' 积分') : '—'}</span>
        ${p.tags}
      </div>
    </div>`;
}

// accountRow 列表视图单行（五列：平台 / 账号 / 积分 / 状态 / 操作）。
// 行本身不可点（行内已有停用/删除等破坏性动作），只有积分单元格与昵称各自可点。
function accountRow(a) {
  const p = accountParts(a);
  const expiring = a.expiring > 0 ? ` <span class="credit-expiring">(临期${a.unit === 'token' ? fmt.int(a.expiring) : fmt.num(a.expiring)})</span>` : '';
  return `
      <tr class="acct-row${p.disabled ? ' disabled-row' : ''}${p.cooling ? ' cooling-row' : ''}">
        <td class="cell-platform">${chBadge(a.channel)}</td>
        <td class="cell-acct">${p.nameHtml}<div class="cell-uid">UID: ${esc(shortUid(a.uid))}</div></td>
        <td class="num cell-credits acct-credits clickable" data-acc="${esc(a.uid)}" data-act="detail" title="点击查看额度明细" role="button" tabindex="0">${creditText(a)}${expiring}</td>
        <td class="cell-tags">${p.tags}</td>
        <td class="cell-ops">${p.ops}</td>
      </tr>`;
}

// accountTableHtml 列表视图整表（**单表**，唯一一处表头）：
// 表体按渠道排序后混排（不分组、无分组行、无渠道小计——渠道合计只住上方汇总条）。
// 窄屏由 .tbl-scroll 横向滚动展示全部五列，不裁列、不降级回卡片。
function accountTableHtml(rows) {
  return `<div class="tbl-scroll"><table class="acct-table"><thead><tr>`
    + `<th class="col-platform">平台</th><th class="col-acct">账号</th><th class="num col-credits">积分</th>`
    + `<th class="col-status">状态</th><th class="col-ops">操作</th></tr></thead>`
    + `<tbody>${rows.map(accountRow).join('')}</tbody></table></div>`;
}

async function loadAccounts() {
  accounts = await api('/core/state').then((s) => s.accounts);
  await loadChannelButtons();
  renderAccounts();
  await loadPluginAuths();
}

// Optional backend view: credential records need not belong to a channel/account.
async function loadPluginAuths() {
  const box = $$('#pluginAuths');
  let result;
  try { result = await api('/core/plugin-auths'); }
  catch (_) { box.classList.add('hidden'); return; } // older cores may not expose this view
  const rows = Array.isArray(result) ? result : (result.auths || result.credentials || []);
  if (!rows.length) { box.classList.add('hidden'); return; }
  box.classList.remove('hidden');
  box.innerHTML = '<h3>插件凭据</h3>' + rows.map((r) => {
    const id = r.plugin_id || '';
    const name = credentialPlugins.find((p) => p.plugin_id === id)?.name || id;
    return `<div class="plugin-auth-row"><b>${esc(name)}</b><span>${esc(r.nickname || r.name || r.uid || r.id || '已授权')}</span><span>${esc(r.status || r.state || '')}</span></div>`;
  }).join('');
}
$$('#acctList').addEventListener('click', async (e) => {
  const btn = e.target.closest('[data-act]');
  if (!btn) return;
  const { acc, act } = btn.dataset;
  const map = {
    refresh: '/core/accounts/' + acc + '/refresh',
    checkin: '/core/accounts/' + acc + '/checkin',
    disable: '/core/accounts/' + acc + '/disable',
    detail: '/core/accounts/' + acc + '/resource_detail',
    remove: '/core/accounts/' + acc + '/remove',
  };
  try {
    if (act === 'detail') {
      const items = await api(map.detail);
      showDetail(items);
      return;
    }
    if (act === 'disable' && !await confirmBox('停用账号', '确定要切换该账号的启用状态吗？')) return;
    if (act === 'remove' && !await confirmBox('删除账号', '确定要从面板移除该账号吗？<br><span class="ov-note">凭据文件与统计保留，重新同步凭据可恢复</span>')) return;
    const r = await api(map[act], act === 'remove' ? { method: 'POST' } : undefined);
    toast(r.message || '成功', 'ok');
    loadAccounts();
  } catch (err) { toast('失败：' + err.message, 'err'); }
});
$$('#btnRefreshAll').addEventListener('click', async () => {
  // 全部账号刷新交给 core 后台串行执行（一次一个插件进程 + 间隔），前端不再自己循环发请求：
  // 前端 for 循环会在浏览器侧瞬间并发几十个请求，core 侧同时也是几十个进程（W3-20 要避免的）。
  try {
    const r = await api('/core/accounts/refresh_all', { method: 'POST' });
    toast(r.message || '已开始刷新全部账号', 'ok');
    setTimeout(loadAccounts, 1500);
  } catch (err) { toast('失败：' + err.message, 'err'); }
});
$$('#btnCheckinAll').addEventListener('click', async () => {
  if (!await confirmBox('全部签到', '确定要触发所有支持签到的账号签到吗？')) return;
  try {
    const r = await api('/core/accounts/checkin_all', { method: 'POST' });
    toast(r.message || '全部签到完成', 'ok'); loadAccounts();
  } catch (err) { toast('失败：' + err.message, 'err'); }
});
// 「显示异常账号」开关（旧版 localStorage['acct-show-na']）：只影响渲染，不重新拉数据。
// 异常账号 = 冷却中 / 已停用 / 额度耗尽的账号（选号会跳过的那些），默认隐藏。
const showNaBox = $$('#acctShowNa');
if (showNaBox) {
  showNaBox.checked = showNa;
  showNaBox.addEventListener('change', () => {
    showNa = showNaBox.checked;
    localStorage.setItem(SHOW_NA_KEY, showNa ? '1' : '0');
    renderAccounts();
  });
}
// 点账号昵称改名（旧版 #renameOverlay）：显示名是 core 本地字段，走 POST /core/accounts/{uid}/nickname。
let renameUid = null;
function openRename(uid, currentName) {
  renameUid = uid;
  $$('#rnUid').textContent = uid;
  $$('#rnInput').value = currentName || '';
  $$('#renameOverlay').classList.remove('hidden');
  $$('#rnInput').focus();
}
function closeRename() {
  $$('#renameOverlay').classList.add('hidden');
  renameUid = null;
}
$$('#acctList').addEventListener('click', (e) => {
  const el = e.target.closest('[data-rename]');
  if (el) openRename(el.dataset.rename, el.dataset.name);
});
$$('#btnRenameCancel').addEventListener('click', closeRename);
$$('#renameOverlay').addEventListener('click', (e) => { if (e.target.id === 'renameOverlay') closeRename(); });
$$('#rnInput').addEventListener('keydown', (e) => { if (e.key === 'Enter') $$('#btnRenameSave').click(); });
$$('#btnRenameSave').addEventListener('click', async () => {
  if (!renameUid) return;
  const nickname = $$('#rnInput').value.trim();
  if (!nickname) { toast('显示名不能为空', 'err'); return; }
  try {
    await api('/core/accounts/' + encodeURIComponent(renameUid) + '/nickname', { method: 'POST', body: JSON.stringify({ nickname }) });
    toast('显示名已更新', 'ok');
    closeRename();
    loadAccounts();
  } catch (err) { toast('失败：' + err.message, 'err'); }
});

function showDetail(items) {
  const rows = items.map((i) => {
    const remain = i.unit === 'token' ? fmt.int(i.remain) + ' token' : fmt.num(i.remain) + ' 积分';
    return `<tr><td>${i.name}</td><td>${remain}</td><td>${i.info_only ? '仅展示' : '可用'}</td><td>${i.expire_at || '—'}</td></tr>`;
  }).join('');
  const box = $$('#detailOverlay') || createDetailOverlay();
  box.querySelector('.ov-body').innerHTML = `<table class="fee-table"><tr><th>名称</th><th>剩余</th><th>类型</th><th>到期</th></tr>${rows}</table>`;
  box.classList.remove('hidden');
}
function createDetailOverlay() {
  const d = document.createElement('div');
  d.id = 'detailOverlay';
  d.className = 'overlay hidden';
  d.innerHTML = `<div class="overlay-box"><h3>额度明细</h3><div class="ov-body"></div><div class="ov-actions"><button class="btn" id="detailClose">关闭</button></div></div>`;
  document.body.appendChild(d);
  d.querySelector('#detailClose').addEventListener('click', () => d.classList.add('hidden'));
  return d;
}

// 渠道入口按钮：普通渠道一个按钮；声明 multi_channels 的插件（自定义模型）一个「实例列表」入口。
// 渠道实例由插件自动声明/用户自建，core 不保留独立的渠道管理页（W3-43/W3-44）。
let channelButtons = [];      // 出「＋ 名称」按钮的渠道实例
let providerPlugins = [];     // 实例由用户自建的插件
let credentialPlugins = [];   // 无渠道但可发起凭据授权的插件
async function loadChannelButtons() {
  const [chans, plugs] = await Promise.all([api('/core/channels'), api('/core/plugins')]);
  providerPlugins = (plugs || []).filter((p) => p.installed && p.multi_channels);
  // 凭据入口由插件认证能力决定，不以是否拥有模型渠道为资格门槛。
  credentialPlugins = (plugs || []).filter((p) => p.installed &&
    (p.capabilities || []).includes('auth.begin'));
  const multi = new Set(providerPlugins.map((p) => p.plugin_id));
  // providerIds 含所有实例（含停用），按 ID 定序，保证配色/排序不随启用状态跳变
  state.providerIds = chans.filter((c) => multi.has(c.plugin_id)).map((c) => c.channel_id).sort();
  state.channelNames = Object.fromEntries(chans.map((c) => [c.channel_id, c.display_name || c.channel_id]));
  state.pluginSchema = Object.fromEntries((plugs || []).map((p) => [p.plugin_id, p.config_schema || null]));
  // 渠道入口只用于渠道实例配置；插件凭据入口独立列出（包括无渠道插件）。
  // 旧 free 声明只用于隐藏纯匿名实例的渠道按钮，不能剥夺插件凭据入口。
  channelButtons = chans.filter((c) => !multi.has(c.plugin_id) && c.enabled && !c.anonymous);
  const btns = channelButtons.slice().sort((a, b) => chOrder(a.channel_id, b.channel_id)).map((c) => {
    const color = chColor(c.channel_id);
    return `<button class="btn primary alt" style="background:${color};border-color:${color}" data-add-channel="${esc(c.channel_id)}" title="${esc(c.display_name || c.channel_id)}">＋ ${esc(c.display_name || c.channel_id)}</button>`;
  });
  // 旧版把「自定义模型」钉在最末：一个插件一个入口，点开是 Provider 列表
  btns.push(...providerPlugins.map((p) =>
    `<button class="btn primary alt" style="background:${CH_COLORS.custom};border-color:${CH_COLORS.custom}" data-provider-panel="${esc(p.plugin_id)}" title="${esc(p.description || p.plugin_id)}">＋ ${esc(p.name || p.plugin_id)}</button>`));
  btns.push(...credentialPlugins.map((p) =>
    `<button class="btn primary alt" style="background:${CH_COLORS.custom};border-color:${CH_COLORS.custom}" data-add-plugin="${esc(p.plugin_id)}" title="${esc(p.description || p.plugin_id)}">＋ ${esc(p.name || p.plugin_id)} 凭据</button>`));
  $$('#accountAddButtons').innerHTML = btns.join('') || '<span class="ov-note">尚未安装可添加凭据的插件，请前往「插件管理」</span>';
}
$$('#accountAddButtons').addEventListener('click', async (e) => {
  const plugin = e.target.closest('[data-add-plugin]');
  if (plugin) { safe(openLoginWizard({ pluginID: plugin.dataset.addPlugin })); return; }
  const entry = e.target.closest('[data-provider-panel]');
  if (entry) { safe(openCustomModels(entry.dataset.providerPanel)); return; }
  const btn = e.target.closest('[data-add-channel]');
  if (!btn) return;
  const id = btn.dataset.addChannel;
  const ch = channelButtons.find((c) => c.channel_id === id);
  // 声明了 auth.begin → 通用登录向导；否则若插件给了 config.schema → 配置表单（密钥/基址）。
  // 无认证能力时仍可进入渠道配置表单；纯工具插件走独立凭据入口。
  if ((ch?.capabilities || []).includes('auth.begin')) safe(openLoginWizard(id));
  else if (state.pluginSchema?.[ch?.plugin_id]) safe(openChannelWizard(id));
  else toast('该渠道无需添加账号，可直接使用', 'ok');
});

// ---------- Provider 列表（旧版 #customModelsOverlay 的等价物：一插件 N 实例，ID 即命名空间前缀） ----------
const cmOverlay = $$('#customModelsOverlay');
const peOverlay = $$('#providerEditor');
let cmPlugin = null;        // 当前管理的插件（name/config_schema）
let cmRows = [];            // 其实例详情（含脱敏 config 与 models）
let peEditing = null;       // 编辑中的渠道 ID；null=新增
let peModels = [];          // 「测试连接」带回来的模型清单，保存时一并下发

async function openCustomModels(pluginID) {
  const plugs = await api('/core/plugins');
  cmPlugin = (plugs || []).find((p) => p.plugin_id === pluginID);
  if (!cmPlugin) throw new Error('插件未安装：' + pluginID);
  $$('#cmTitle').textContent = cmPlugin.name || pluginID;
  await reloadProviderRows();
  cmOverlay.classList.remove('hidden');
}

async function reloadProviderRows() {
  const chans = await api('/core/channels');
  const own = (chans || []).filter((c) => c.plugin_id === cmPlugin.plugin_id);
  // 列表要显示基址与模型数，得逐实例取详情（实例数个位，且 GET 详情不会 spawn 插件进程）
  cmRows = await Promise.all(own.map((c) => api('/core/channels/' + encodeURIComponent(c.channel_id))
    .then((d) => Object.assign({}, c, d)).catch(() => ({ ...c, config: {}, models: [] }))));
  cmRows.sort((a, b) => (a.channel_id < b.channel_id ? -1 : a.channel_id > b.channel_id ? 1 : 0));
  renderProviderRows();
}

function renderProviderRows() {
  const list = $$('#cmList');
  if (!cmRows.length) { list.innerHTML = '<div class="cm-empty">还没有 Provider，点「＋ 新增 Provider」接入任意兼容端点。</div>'; return; }
  list.innerHTML = cmRows.map((r) => {
    const cfg = r.config || {}, models = r.models || [];
    return `<div class="cm-row">
      <span class="cm-dot" style="background:${chColor(r.channel_id)}"></span>
      <div class="cm-main"><b>${esc(r.display_name || r.channel_id)}</b><span class="cm-id">${esc(r.channel_id)}/</span></div>
      <span class="cm-url" title="${esc(cfg.base_url || '')}">${esc(cfg.base_url || '未配置基址')}</span>
      <span class="cm-meta">${models.length} 模型 · ${r.enabled ? '启用' : '停用'}</span>
      <span class="cm-ops">
        <button class="btn small" data-pe-edit="${esc(r.channel_id)}">编辑</button>
        <button class="btn small danger" data-pe-del="${esc(r.channel_id)}">删除</button>
      </span>
    </div>`;
  }).join('');
}

function peMsg(text, kind) {
  const el = $$('#peMsg');
  el.textContent = text;
  el.className = 'ov-note' + (kind ? ' ' + kind : '');
}

// 密钥明文只在用户**显式点击**时向后端取（W3-45：ww 也当凭据管理器用）。
// 明文不缓存、不回填 input.value 之外的地方，日志里也不留（core 侧审计只记字段名）。
function revealSecret(btn) {
  const key = btn.dataset.reveal;
  safe((async () => {
    const res = await api('/core/channels/' + encodeURIComponent(peEditing) + '/secret?key=' + encodeURIComponent(key));
    const input = $$all('#peSchema [data-key]').find((el) => el.dataset.key === key);
    if (!input) throw new Error('表单里没有字段 ' + key);
    input.value = res.value;
    input.dataset.revealed = '1';   // 标记为明文，复制/关闭前不重新脱敏
    btn.textContent = '已显示';
    btn.disabled = true;
    peMsg(`已显示 ${key} 明文（仅本页内存，不会写入日志）`, 'ok');
  })());
}

function openProviderEditor(channelID) {
  peEditing = channelID || null;
  peModels = [];
  const row = channelID ? cmRows.find((r) => r.channel_id === channelID) : null;
  $$('#peTitle').textContent = channelID ? '编辑 Provider：' + channelID : '新增 Provider';
  $$('#peID').value = channelID || '';
  // 标识即模型前缀；改名会迁移账号/池/账本/规则（W3-45），允许但不是零成本，故显式提示
  $$('#peID').disabled = false;
  $$('#peID').title = channelID ? '改名会同步迁移该渠道的账号、冷却状态、用量账本与渠道级规则' : '';
  $$('#peName').value = row ? row.display_name || '' : '';
  $$('#peSchema').innerHTML = cmPlugin?.config_schema
    ? schemaForm(cmPlugin.config_schema, (row && row.config) || {}, 'pe_', channelID ? cmPlugin.plugin_id : '')
    : '<div class="ov-tip">该插件未提供 config.schema</div>';
  peMsg('建议先「测试连接」：连通后会自动导入上游模型清单。');
  peOverlay.classList.remove('hidden');
  $$('#peID').focus();
}

async function deleteProvider(id) {
  if (!(await confirmBox('删除 Provider', `删除 <b>${esc(id)}</b> 及其账号？凭据与用量流水保留，随时可重建同名 Provider。`))) return;
  try {
    await api('/core/channels/' + encodeURIComponent(id), { method: 'DELETE' });
    toast('已删除 ' + id, 'ok');
    await Promise.all([reloadProviderRows(), loadAccounts()]);
  } catch (err) { toast('删除失败：' + err.message, 'err'); }
}

$$('#peSchema').addEventListener('click', (e) => {
  const btn = e.target.closest('[data-reveal]');
  if (btn) { safe(revealSecret(btn)); return; }
});

$$('#cmAdd').addEventListener('click', () => safe(openProviderEditor(null)));
$$('#cmClose').addEventListener('click', () => cmOverlay.classList.add('hidden'));
$$('#peCancel').addEventListener('click', () => peOverlay.classList.add('hidden'));
$$('#cmList').addEventListener('click', (e) => {
  const ed = e.target.closest('[data-pe-edit]');
  if (ed) { safe(openProviderEditor(ed.dataset.peEdit)); return; }
  const del = e.target.closest('[data-pe-del]');
  if (del) safe(deleteProvider(del.dataset.peDel));
});

$$('#peTest').addEventListener('click', async () => {
  const cfg = collectForm('peSchema');
  $$('#peTest').disabled = true;
  peMsg('测试中：用这份配置拉上游模型清单…');
  try {
    const res = await api('/core/channels/test', { method: 'POST', body: JSON.stringify(
      { plugin_id: cmPlugin.plugin_id, channel_id: peEditing || '', config: cfg }) });
    peModels = (res.models || []).map((m) => m.id || m).filter(Boolean);
    peMsg(`${res.message} · 模型 ${peModels.length} 个${res.ok ? '，保存后生效' : ''}`, res.ok ? 'ok' : 'err');
  } catch (err) { peMsg('测试失败：' + err.message, 'err'); }
  finally { $$('#peTest').disabled = false; }
});

$$('#peSave').addEventListener('click', async () => {
  const id = $$('#peID').value.trim(), name = $$('#peName').value.trim() || id;
  const cfg = collectForm('peSchema');
  if (!id) { peMsg('请填写渠道标识', 'err'); return; }
  for (const k of cmPlugin?.config_schema?.required || []) {
    if (cfg[k] == null || String(cfg[k]).trim() === '') { peMsg('请填写 ' + (cmPlugin.config_schema.properties?.[k]?.title || k), 'err'); return; }
  }
  $$('#peSave').disabled = true;
  const isEdit = !!peEditing;   // 先记下：下面会把 peEditing 更新成新 ID，之后就不能再拿它判新增/编辑
  try {
    if (isEdit) {
      // 带 channel_id = 改名请求（服务端会迁移账号/池/账本/规则，W3-45）
      await api('/core/channels/' + encodeURIComponent(peEditing), { method: 'PUT', body: JSON.stringify(
        { channel_id: id, display_name: name, config: cfg, ...(peModels.length ? { models: peModels } : {}) }) });
      peEditing = id;   // 后续同一编辑器内的「显示密钥」请求要用新 ID
    } else {
      await api('/core/channels', { method: 'POST', body: JSON.stringify(
        { channel_id: id, plugin_id: cmPlugin.plugin_id, display_name: name, config: cfg, models: peModels }) });
    }
    peOverlay.classList.add('hidden');
    toast(isEdit ? 'Provider 已保存' : 'Provider 已添加', 'ok');
    await Promise.all([reloadProviderRows(), loadAccounts()]);
  } catch (err) { peMsg('保存失败：' + err.message, 'err'); }
  finally { $$('#peSave').disabled = false; }
});

// 渠道配置表单仍用于需要 base_url/API Key 的单实例渠道（非 multi_channels 插件），不提供独立渠道管理页。
async function loadChannels() { return loadChannelButtons(); }

// ---------- 单实例渠道配置表单（由已安装插件的 config.schema 生成） ----------
const wizard = $$('#channelWizard');
let wizardCtx = { editing: null, pluginID: null, pluginName: '', schema: null, formVals: {} };

async function openChannelWizard(channelId) {
  const chans = await api('/core/channels');
  const ch = chans.find((c) => c.channel_id === channelId);
  if (!ch) throw new Error('渠道不存在或插件未安装：' + channelId);
  const detail = await api('/core/channels/' + encodeURIComponent(channelId));
  wizardCtx = { editing: channelId, pluginID: ch.plugin_id, pluginName: ch.display_name,
    schema: detail.config_schema, formVals: detail.config || {} };
  $$('#cwTitle').textContent = '配置 ' + (ch.display_name || ch.channel_id);
  wizard.classList.remove('hidden');
  renderWizard();
}

// 由 JSON Schema 动态生成表单（支持 string/integer/number/boolean/array/object）
//
// revealFor 非空时，password 字段旁额外给一个「显示密钥」按钮：明文只能由用户显式点击
// 向后端单独索取（W3-45），列表/详情接口永远只给脱敏值。
function schemaForm(schema, vals, idPrefix, revealFor) {
  const props = (schema && schema.properties) || {};
  const req = (schema && schema.required) || [];
  const html = (v) => esc(v);
  return Object.entries(props).map(([k, d]) => {
    const v = vals[k] == null ? (d.default == null ? '' : d.default) : vals[k];
    const label = (d.title || k) + (req.includes(k) ? ' *' : '');
    const id = idPrefix + k;
    if (Array.isArray(d.enum) && d.enum.length) {
      const names = Array.isArray(d.enumNames) ? d.enumNames : d.enum;
      return `<label class="frow">${html(label)}<select class="ipt" id="${html(id)}" data-key="${html(k)}" data-type="string">${d.enum.map((o, i) => `<option value="${html(o)}" ${String(v) === String(o) ? 'selected' : ''}>${html(names[i] || o)}</option>`).join('')}</select></label>`;
    }
    if (d.type === 'boolean') {
      return `<label class="frow"><input type="checkbox" id="${html(id)}" data-key="${html(k)}" data-type="boolean" ${v ? 'checked' : ''}> ${html(label)}</label>`;
    }
    if (d.type === 'array') {
      return `<label class="frow">${html(label)}<input class="ipt" id="${html(id)}" data-key="${html(k)}" data-type="array" value="${html(Array.isArray(v) ? v.join(', ') : v)}" placeholder="逗号分隔"></label>`;
    }
    if (d.type === 'object') {
      return `<label class="frow">${html(label)}<input class="ipt" id="${html(id)}" data-key="${html(k)}" data-type="object" value="${html(typeof v === 'object' ? JSON.stringify(v) : v)}" placeholder='{"Header":"值"}'></label>`;
    }
    const t = d.format === 'password' ? 'password' : (d.type === 'integer' || d.type === 'number' ? 'number' : 'text');
    const ph = d.description || d.default || '';
    // 密钥字段：给一个显式「显示」开关（只在编辑已有实例、且当前值是脱敏值时才有意义）
    const reveal = (revealFor && d.format === 'password')
      ? `<button type="button" class="btn small" data-reveal="${html(k)}" title="从本机 core 取回明文（不经日志）">显示密钥</button>`
      : '';
    return `<label class="frow">${html(label)}<span class="ipt-row"><input class="ipt" id="${html(id)}" data-key="${html(k)}" data-type="${html(d.type || 'string')}" placeholder="${html(ph)}" value="${html(v)}">${reveal}</span></label>`;
  }).join('');
}

function collectForm(idPrefix) {
  const out = {};
  $$all('#' + idPrefix + ' [data-key]').forEach((el) => {
    const k = el.dataset.key, t = el.dataset.type;
    if (t === 'boolean') out[k] = el.checked;
    else if (t === 'array') out[k] = el.value.split(',').map((x) => x.trim()).filter(Boolean);
    else if (t === 'object') { try { out[k] = JSON.parse(el.value); } catch (_) { out[k] = {}; } }
    else if (t === 'integer' || t === 'number') out[k] = el.value === '' ? null : Number(el.value);
    else out[k] = el.value;
  });
  return out;
}

function renderWizard() {
  $$('#cwNext').textContent = '保存';
  $$('#cwBody').innerHTML = `
    <div class="ov-note">配置 <b>${esc(wizardCtx.pluginName || wizardCtx.pluginID)}</b>（由插件 config.schema 生成）</div>
    <div id="fw">${wizardCtx.schema ? schemaForm(wizardCtx.schema, wizardCtx.formVals, 'sc_') : '<div class="ov-tip">该插件未提供 config.schema</div>'}</div>`;
}

$$('#cwCancel').addEventListener('click', () => { wizard.classList.add('hidden'); });
$$('#cwNext').addEventListener('click', async () => {
  const cfg = collectForm('cwBody');
  for (const k of wizardCtx.schema?.required || []) {
    if (cfg[k] == null || String(cfg[k]).trim() === '') { toast('请填写 ' + (wizardCtx.schema.properties?.[k]?.title || k), 'warn'); return; }
  }
  $$('#cwNext').disabled = true;
  try {
    await api('/core/channels/' + encodeURIComponent(wizardCtx.editing), { method: 'PUT', body: JSON.stringify({ config: cfg }) });
    wizard.classList.add('hidden');
    toast('渠道配置已保存', 'ok');
    safe(loadChannelButtons());
  } catch (err) { toast('保存失败：' + err.message, 'err'); }
  finally { $$('#cwNext').disabled = false; }
});

// ---------- Tab: 用量流水 ----------
async function loadUsage() {
  const u = await api('/core/usage?days=' + state.days + '&offset=' + (state.offset || 0));
  $$('#ucTokens').textContent = fmt.int(u.tokens);
  $$('#ucReqs').textContent = fmt.int(u.requests);
  $$('#ucSpend').textContent = fmt.num(u.spend);
  $$('#ucEarn').textContent = fmt.num(u.earn);
  $$('#ucCache').textContent = u.cache_ratio == null ? '—' : (u.cache_ratio * 100).toFixed(0) + '%';
  // 渠道分布不再单独柱状：合并进下方复合图（折线 66% + 饼图 30%，单 canvas 共用图例）
  const bd = u.by_day || [];
  const labels = bd.map((d) => d.day);
  // 构造 name→id 映射供取色（by_channel 卡片里有 channel id 与 name）
  const idOf = {};
  (u.by_channel || []).forEach((c) => { idOf[c.name || c.channel] = c.channel; });
  const hasSeries = (u.by_channel || [])
    .map((c) => (c.name || c.channel))
    .filter((nm) => bd.some((d) => (d.by_channel && d.by_channel[nm]) > 0));
  const lc = $$('#usageCharts');
  usageChart = makeChart(lc, usageChart);
  if (usageChart) {
    if (!bd.length || !hasSeries.length) {
      lc.innerHTML = '<div class="lc-empty">暂无数据（流水自本功能上线后开始记录）</div>';
      usageChart.dispose(); usageChart = null;
    } else {
      const lineSeries = hasSeries.map((nm) => ({
        name: nm, color: chColor(idOf[nm] || nm),
        values: bd.map((d) => { const v = d.by_channel && d.by_channel[nm]; return v > 0 ? v : null; }),
      }));
      // 饼图：窗口内各渠道 token 占比（旧版渠道分布的替代，且更直观）
      const pieData = (u.by_channel || []).filter((c) => c.tokens > 0).map((c) => ({
        name: c.name || c.channel, value: c.tokens, itemStyle: { color: chColor(c.channel) },
      }));
      usageChart.setOption(usageChartsOption(labels, lineSeries, pieData), true);
      usageChart.resize();
    }
  }
  const list = $$('#usageList');
  list.innerHTML = `<div class="fee-card"><table class="fee-table"><tr><th>渠道</th><th>Token</th><th>消耗</th></tr>
    ${u.by_channel.map((c) => `<tr><td>${c.name}</td><td>${fmt.int(c.tokens)}</td><td>${c.spend == null ? '—' : fmt.num(c.spend) + ' 积分'}</td></tr>`).join('')}</table></div>`;
  // 模型榜（旧版模型表同构：模型/渠道/请求/Token/日均/缓存；速度列需性能引擎，ww3 暂无 → 不列）
  const bm = u.by_model || [];
  const winDays = Math.max(1, state.days);
  $$('#usageModels').innerHTML = bm.length ? `<div class="fee-card"><h4>模型用量排行</h4>
    <table class="fee-table"><tr><th>模型</th><th>渠道</th><th>请求</th><th>Token</th><th title="窗口内日均（Token 总量 ÷ 天数）">日均</th><th title="缓存命中 ÷ 该模型「上报了缓存维度」的请求 prompt 合计；上游不提供该维度时显示「—」">缓存</th></tr>
    ${bm.map((m) => {
    const daily = Math.round((m.tokens || 0) / winDays);
    const cache = m.cache_prompt > 0 ? ((m.cached_tokens / m.cache_prompt) * 100).toFixed(0) + '%' : '—';
    return `<tr><td>${m.model}</td><td>${chName(m.channel)}</td><td>${fmt.int(m.requests)}</td><td>${fmt.int(m.tokens)}</td><td>${fmt.int(daily)}</td><td>${cache}</td></tr>`;
  }).join('')}</table></div>` : '';
  loadCredits();
}

// 积分流水（后端 /core/credits，已倒序：新的在前）
const CREDIT_KIND = { earn: ['入账', 'ok'], spend: ['消耗', 'warn'], expire: ['过期', 'danger'] };
// 积分流水分页（旧版 RECENT_PAGE_SIZE 同款）：列表可能很长，分页展示
let creditRows = [], creditPage = 0;
const CREDIT_PAGE_SIZE = 20;
async function loadCredits() {
  creditRows = await api('/core/credits?days=' + state.days + '&offset=' + (state.offset || 0));
  creditPage = 0;
  renderCreditChart(creditRows);
  renderCreditPage();
}
function renderCreditPage() {
  const box = $$('#creditList');
  const rows = creditRows;
  const total = Math.max(1, Math.ceil(rows.length / CREDIT_PAGE_SIZE));
  if (creditPage >= total) creditPage = total - 1;
  const slice = rows.slice(creditPage * CREDIT_PAGE_SIZE, (creditPage + 1) * CREDIT_PAGE_SIZE);
  box.innerHTML = slice.length ? `<div class="fee-card"><table class="fee-table"><tr><th>时间</th><th>账号</th><th>渠道</th><th>类型</th><th>变动</th><th>余额</th><th>备注</th></tr>
    ${slice.map((c) => {
    const [label, cls] = CREDIT_KIND[c.kind] || [c.kind || '—', ''];
    const sign = c.amount > 0 ? '+' : '';
    return `<tr><td>${(c.ts || '').replace('T', ' ').slice(0, 16)}</td><td title="${esc(c.uid)}">${esc(shortUid(c.uid))}</td><td>${chName(c.channel)}</td>` +
      `<td><span class="chip ${cls}">${label}</span></td><td>${sign}${Number(c.amount).toFixed(1)}</td>` +
      `<td>${c.after == null ? '—' : Number(c.after).toFixed(1)}</td><td>${esc(c.note || '')}</td></tr>`;
  }).join('')}</table></div>` : '<div class="fee-card"><div class="ucard-label">暂无积分流水</div></div>';
  $$('#pgInfo').textContent = `${rows.length ? creditPage + 1 : 0} / ${total}`;
  $$('#pgPrev').disabled = creditPage <= 0;
  $$('#pgNext').disabled = creditPage >= total - 1;
}
$$('#pgPrev').addEventListener('click', () => { if (creditPage > 0) { creditPage--; renderCreditPage(); } });
$$('#pgNext').addEventListener('click', () => { creditPage++; renderCreditPage(); });
// 子 tab：Token 用量 / 积分流水（旧版双 tab 同构）
$$('#usageSubs').addEventListener('click', (e) => {
  const b = e.target.closest('.subtab');
  if (!b) return;
  $$all('#usageSubs .subtab').forEach((x) => x.classList.toggle('active', x === b));
  $$('#subToken').classList.toggle('hidden', b.dataset.usub !== 'token');
  $$('#subCredits').classList.toggle('hidden', b.dataset.usub !== 'credits');
  if (b.dataset.usub === 'credits') safe(loadCredits);
  else if (usageChart) usageChart.resize();
});
$$('#usageRange').addEventListener('click', (e) => {
  if (!e.target.classList.contains('seg-btn')) return;
  $$all('#usageRange .seg-btn').forEach((b) => b.classList.toggle('active', b === e.target));
  state.days = +e.target.dataset.days;
  state.offset = +(e.target.dataset.offset || 0); // 昨日 = days 1 + offset 1
  loadUsage();
});
$$('#btnRefreshUsage').addEventListener('click', loadUsage);

// ---------- Tab: 统计 ----------
async function loadStats() {
  const s = await api('/core/stats');
  const cards = [
    { l: '账号总数', v: fmt.int(s.accounts_total) },
    { l: '今日到期', v: fmt.int(s.accounts_expiring_today), c: 'warn' },
    { l: '登录态异常', v: fmt.int(s.accounts_stale), c: 'danger' },
    { l: '冷却中', v: fmt.int(s.accounts_cooling), c: 'warn' },
    { l: '今日消耗', v: fmt.num(s.today_spend), c: 'warn' },
    { l: '今日入账', v: fmt.num(s.today_earn), c: 'ok' },
    { l: '今日轮换', v: fmt.int(s.rotations_today) },
  ];
  $$('#statsCards').innerHTML = cards.map((c) => `<div class="ucard"><div class="ucard-label">${c.l}</div><div class="ucard-value ${c.c || ''}">${c.v}</div></div>`).join('');
  // 近 7 天 token 曲线已删（与「用量流水」页的 Token 曲线重复，用户 W3-60 五轮要求）。
  // 本页只保留旧版统计页的事实区块：卡片 / 渠道分布 / 模型消耗榜 / 降级 / 请求日志 / 失败 / 异常 / 提醒。
  // 渠道维度（今日）与异常账号清单（后端 /core/stats 的 channels / abnormal）
  const chs = s.channels || [];
  $$('#statsChannels').innerHTML = chs.length ? `<div class="fee-card"><h4>今日渠道分布</h4>
    <table class="fee-table"><tr><th>渠道</th><th>请求</th><th>Token</th><th>错误</th><th>轮换</th></tr>
    ${chs.map((c) => `<tr><td>${c.name}</td><td>${fmt.int(c.requests)}</td><td>${fmt.int(c.tokens)}</td><td>${fmt.int(c.errors)}</td><td>${fmt.int(c.rotations)}</td></tr>`).join('')}</table></div>` : '';
  // 降级记录（旧版 stats.Fallbacks；空则隐藏整块）
  const fbs = s.fallbacks || [];
  $$('#statsFallbacks').innerHTML = fbs.length ? `<div class="fee-card"><h4>降级记录</h4>
    <table class="fee-table"><tr><th>时刻</th><th>原模型</th><th>实际模型</th><th>渠道</th></tr>
    ${fbs.map((f) => `<tr><td>${f.ts}</td><td>${esc(f.from)}</td><td>${esc(f.to)}</td><td>${esc(f.channel)}</td></tr>`).join('')}</table></div>` : '';
  const ab = s.abnormal || [];
  $$('#statsAbnormal').innerHTML = ab.length ? `<div class="warnings"><div class="warn-title">${svgIcon('warn', 14)} 异常账号</div><ul>
    ${ab.map((a) => `<li>${a.nickname}（${a.channel}）：${a.reason}</li>`).join('')}</ul></div>` : '';
  // 今日模型消耗榜（旧版 stats.Models；只统计今日、按 token 降序）。
  // 数据来自 /core/stats 的 by_model（后端已按今日聚合），不额外发请求。
  const bm = (s.by_model || []).slice(0, 20);
  $$('#statsModels').innerHTML = bm.length ? `<div class="fee-card"><h4>今日模型消耗榜</h4>
    <table class="fee-table"><tr><th>模型</th><th>渠道</th><th>请求</th><th>Token</th></tr>
    ${bm.map((m) => `<tr><td>${esc(m.model)}</td><td>${esc(m.channel)}</td><td>${fmt.int(m.requests)}</td><td>${fmt.int(m.tokens)}</td></tr>`).join('')}</table></div>` : '';
  // 结构化请求日志（旧版 stats 的「请求日志」区块，最近 50 条，最新在前）。
  // 独立端点 /core/logs/requests：只记事实（模型/渠道/账号/ok/errkind/token/耗时），不记正文。
  const rq = await api('/core/logs/requests?limit=50').catch(() => []);
  $$('#statsReqs').innerHTML = (rq || []).length ? `<div class="fee-card"><h4>最近请求</h4>
    <table class="fee-table"><tr><th>时刻</th><th>模型</th><th>渠道</th><th>状态</th><th>Token</th><th>耗时</th><th>首字</th></tr>
    ${rq.map((x) => `<tr><td>${x.ts}</td><td>${esc(x.model)}</td><td>${esc(x.channel || '—')}</td><td>${x.ok ? '✓' : `<span style="color:var(--danger)">${esc(x.err_kind || '错误')}</span>`}</td><td>${fmt.int(x.total_tokens)}</td><td>${x.time_ms ? x.time_ms + 'ms' : '—'}</td><td>${x.first_token_ms ? x.first_token_ms + 'ms' : '—'}</td></tr>`).join('')}</table></div>` : '';
  // 失败汇总（W3-46）：来源是磁盘上的 fail/YYYYMMDD.jsonl，重启后仍在。
  // 包含无法归渠道的失败（channel 为空 = 未路由成功），这是内存环形记不到的那一半。
  const fl = await api('/core/logs/fails?days=1&limit=50').catch(() => []);
  $$('#statsFails').innerHTML = (fl || []).length ? `<div class="fee-card"><h4>今日失败 <span class="chip warn">${fl.length}</span></h4>
    <table class="fee-table"><tr><th>时刻</th><th>模型</th><th>渠道</th><th>错误</th><th>摘要</th><th>耗时</th></tr>
    ${fl.map((x) => `<tr><td>${esc((x.ts || '').slice(11, 19))}</td><td>${esc(x.model)}</td><td>${esc(x.channel || '未路由')}</td><td><span style="color:var(--danger)">${esc(x.err_kind || '错误')}</span></td><td title="${esc(x.message || '')}">${esc((x.message || '').slice(0, 60))}</td><td>${x.time_ms ? x.time_ms + 'ms' : '—'}</td></tr>`).join('')}</table></div>` : '';
  $$('#warnings').innerHTML = `<div class="warn-title">${svgIcon('warn', 14)} 提醒</div><ul>${s.warnings.map((w) => `<li>${w}</li>`).join('')}</ul>`;
  const logs = await api('/core/logs');
  $$('#logView').textContent = logs.join('\n');
}
$$('#btnRefreshStats').addEventListener('click', () => safe(loadStats()));

// ---------- Tab: 费率 ----------
// effortCell 渲染思考档位（W3-32）——已并入 renderFeesTable 的 effortTag（旧版行内小标形态），保留备用。
function effortCell(m) {
  const list = m.efforts || [];
  if (!list.length) return '<span style="color:var(--muted)">—</span>';
  const def = m.default_effort ? `（默认 ${esc(m.default_effort)}）` : '';
  const noDis = m.can_disable_thinking === false
    ? ' <span class="chip warn" title="上游关闭思考是假关：关掉照样思考照样计费">不可关</span>' : '';
  return `<span class="chip" title="思考档位（上游目录声明）：${esc(list.join('·'))}${def}">${esc(list.join('·'))}</span>${noDis}`;
}

// ---------- Tab: 费率 ----------
// 旧版形态重构：渠道 tab 行（含模型数与积分余额角标）+ 当前渠道模型表。
// 数据源 /core/fees（{channel,name,models:[{id,input,output,context,efforts,…}]}）；
// 余额角标来自 /core/channels 的 credit_sum（core 自己的对账事实，不再 spawn 插件）。
let feesData = [], feesChans = [], feesActive = null;

async function loadFees() {
  // 先给「正在获取」提示再发请求：首次打开（无磁盘缓存）要现拉全渠道明细，可能要几十秒
  $$('#feeTabs').innerHTML = '<div class="empty">正在获取各渠道模型明细…（首次拉取需要逐渠道调用上游，请稍候）</div>';
  $$('#feeList').innerHTML = '';
  const [fees, chans] = await Promise.all([api('/core/fees'), api('/core/channels')]);
  feesData = fees || [];
  // 渠道顺序与账号页一致：按显示名字节序（chOrder），自定义 Provider 实例垫底
  feesData.sort((a, b) => chOrder(a.channel, b.channel));
  feesChans = chans || [];
  // 费率页可能先于账号页打开，这里同步刷新渠道名/Provider 集，保证 chOrder/chColor 可用
  state.channelNames = Object.fromEntries(feesChans.map((c) => [c.channel_id, c.display_name || c.channel_id]));
  if (!feesData.some((c) => c.channel === feesActive)) feesActive = feesData.length ? feesData[0].channel : null;
  renderFeesTabs();
  renderFeesTable();
  await autoRefreshEmptyFee();
}

// 打开费率页 = 用户明确想看模型：当前渠道还没清单时自动补拉一次（每会话每渠道一次）。
// 不在 core 启动时批量补刷（W3-42：models 刷新留给运行期 UI，避免无感打真实上游）。
const feesAutoTried = new Set();
async function autoRefreshEmptyFee() {
  const active = feesData.find((x) => x.channel === feesActive);
  if (!active || (active.models || []).length || feesAutoTried.has(active.channel)) return;
  feesAutoTried.add(active.channel);
  try {
    await api('/core/channels/' + encodeURIComponent(active.channel) + '/models/refresh', { method: 'POST' });
    toast('已自动拉取 ' + chName(active.channel) + ' 的模型清单', 'ok');
    safe(loadFees());
  } catch (err) { toast('自动拉取模型失败：' + err.message, 'err'); }
}

// feeBalance：渠道积分余额（credit_sum 是字符串口径；<=0 或缺失不显示角标）
function feeBalance(ch) {
  const c = feesChans.find((x) => x.channel_id === ch);
  const v = c ? Number(c.credit_sum) : NaN;
  return Number.isFinite(v) && v > 0 ? fmt.num(v) : '';
}

function renderFeesTabs() {
  $$('#feeTabs').innerHTML = feesData.map((c) => {
    const bal = feeBalance(c.channel);
    return `<button class="fees-tab ${c.channel === feesActive ? 'active' : ''}" data-feech="${esc(c.channel)}">
      <span class="fees-dot" style="color:${chColor(c.channel)}">●</span> ${esc(c.name)}
      <span class="fees-tab-n">${(c.models || []).length}</span>
      ${bal ? `<span class="fees-tab-bal" title="该渠道可用积分合计">${bal} 积分</span>` : ''}</button>`;
  }).join('') || '<span class="ov-note">尚无渠道费率数据</span>';
}

function renderFeesTable() {
  const c = feesData.find((x) => x.channel === feesActive);
  if (!c) { $$('#feeList').innerHTML = '<div class="empty">没有可选渠道</div>'; return; }
  const models = c.models || [];
  // 倍率单元格（旧版 rateCell 同口径）：unknown / ✦Free / x2.00
  const rateCell = (m) => {
    if (!m.priced) return `<span class="rate-unknown" title="上游未返回，请在客户端自行确认">unknown</span>`;
    if (m.free) return `<span class="rate-free" title="上游标注为免费（x0.00）">✦ Free</span>`;
    return `<span class="rate-paid">x${Number(m.rate).toFixed(2)}</span>`;
  };
  // 上下文小标（旧版 ctxTag）：(1M)，实测/手填加 * 并在 tooltip 标注来源
  const ctxTag = (m) => {
    if (!m.context) return '';
    return ` <span class="ctx-tag" title="上下文窗口：${fmtTokensCompact(m.context)} tokens（上游目录声明）">(${fmtTokensCompact(m.context)})</span>`;
  };
  // 思考档位小标（旧版 effortTag）：[low·high·max]（默认 x）
  const effortTag = (m) => {
    if (!m.efforts || !m.efforts.length) return '';
    const d = m.default_effort ? `（默认 ${esc(m.default_effort)}）` : '';
    return ` <span class="effort-tag" title="思考档位（上游目录声明）：客户端传 reasoning_effort 即可调档">[${esc(m.efforts.join('·'))}]</span>${d ? `<span class="effort-tag">${d}</span>` : ''}`;
  };
  // 能力图标（旧版 capIcons 的 emoji 换成统一 SVG）：图像/思考/工具
  const capIcons = (m) => {
    if (!m.capabilities) return '';
    const caps = [];
    if (m.capabilities.vision) caps.push(`<span class="cap-icon" title="支持图像输入（多模态视觉）">${svgIcon('image', 12)}</span>`);
    if (m.capabilities.reasoning) caps.push(`<span class="cap-icon" title="支持思考/推理模式">${svgIcon('brain', 12)}</span>`);
    if (m.capabilities.tools) caps.push(`<span class="cap-icon" title="支持工具调用">${svgIcon('wrench', 12)}</span>`);
    return caps.length ? ` <span class="cap-icons">${caps.join('')}</span>` : '';
  };
  // 模型单元格（旧版 modelCellHtml 同构）：短名 + 各小标 + 促销标签，下方完整 ID 行
  const modelCell = (m) => {
    if (!m) return '';
    const full = m.id;
    const short = full.includes('/') ? full.slice(full.indexOf('/') + 1) : full;
    const note = m.note ? ` <span class="rate-note"${m.color ? ` style="color:${esc(m.color)}"` : ''}>${esc(m.note)}</span>` : '';
    const tip = [`模型：${full}`, m.context ? `上下文窗口：${fmtTokensCompact(m.context)} tokens` : '上下文窗口：未知']
      .concat(m.max_tokens ? [`最大输出：${fmtTokensCompact(m.max_tokens)} tokens`] : []).join('\n');
    const line = `<div class="mline"><code class="fee-model-copy" data-mid="${esc(full)}" title="${esc(tip)}\n点击复制：${esc(full)}">${esc(short)}</code>${ctxTag(m)}${effortTag(m)}${capIcons(m)}${note}</div>`;
    const idRow = full !== short ? `<span class="full-id" data-mid="${esc(full)}" title="点击复制完整模型 ID：${esc(full)}">${esc(full)}</span>` : '';
    return `<div class="mcell">${line}${idRow}</div>`;
  };
  const body = models.length ? `
      <div class="fee-note">本表以各渠道实际可用模型列表为准；倍率为空的模型表示上游未返回定价（未知）。${c.fetched ? `明细上次更新：${esc(c.fetched)}` : ''}</div>
      <table class="fee-table"><tr><th>模型</th><th>倍率</th><th>模型</th><th>倍率</th></tr>
      ${models.reduce((rows, m, i) => { if (i % 2 === 0) rows.push([m]); else rows[rows.length - 1].push(m); return rows; }, [])
        .map((pair) => `<tr><td>${modelCell(pair[0])}</td><td>${rateCell(pair[0])}</td>${pair[1] ? `<td>${modelCell(pair[1])}</td><td>${rateCell(pair[1])}</td>` : ''}</tr>`).join('')}
      </table>
      <div class="fee-note" style="margin-top:8px">本工具仅聚合转发，不参与定价；渠道费率以各上游官方页面为准。</div>`
    : '<div class="empty">该渠道尚未拉到模型清单，点上方「刷新」按钮拉取。</div>';
  $$('#feeList').innerHTML = `
    <div class="fee-card">
      <h4>${avatar(c.channel, c.name)} ${esc(c.name)}
        <button class="btn small" data-fr="${esc(c.channel)}" data-fact="refresh">刷新</button></h4>
      ${body}</div>`;
}

// 紧凑 token 数（旧版 fmtTokensCompact 同口径）：1000000 → 1M，180000 → 180K
function fmtTokensCompact(n) {
  if (n == null) return '—';
  if (n >= 1000000) return (n % 1000000 === 0 ? n / 1000000 : (n / 1000000).toFixed(1)) + 'M';
  if (n >= 1000) return Math.round(n / 1000) + 'K';
  return String(n);
}

$$('#feeTabs').addEventListener('click', (e) => {
  const t = e.target.closest('[data-feech]');
  if (!t) return;
  feesActive = t.dataset.feech;
  renderFeesTabs();
  renderFeesTable();
  safe(autoRefreshEmptyFee());
});
$$('#feeList').addEventListener('click', async (e) => {
  // 点模型 ID 复制到剪贴板（旧版 fee-model-copy 同交互）
  const code = e.target.closest('.fee-model-copy');
  if (code) { try { await navigator.clipboard.writeText(code.textContent); toast('已复制 ' + code.textContent, 'ok'); } catch (_) { toast(code.textContent); } return; }
  const b = e.target.closest('[data-fact]');
  if (!b) return;
  const ch = b.dataset.fr;
  try { const r = await api('/core/channels/' + ch + '/models/refresh', { method: 'POST' }); toast(r.message || '模型列表已刷新', 'ok'); loadFees(); }
  catch (err) { toast('失败：' + err.message, 'err'); }
});
$$('#btnRefreshFees').addEventListener('click', async () => {
  const chans = await api('/core/channels');
  let n = 0;
  for (const c of chans) {
    try { await api('/core/channels/' + c.channel_id + '/models/refresh', { method: 'POST' }); n++; } catch (_) { /* 单个渠道失败不影响其余 */ }
  }
  toast(`已刷新 ${n} 个渠道的模型列表`, 'ok');
  loadFees();
});

// ---------- 模型查找弹层（旧版 #modelSearchOverlay）----------
// 纯前端本地过滤 `/core/fees`（渠道 → models 已含 id/价格/上下文/档位），不发新端点。
let msFees = null;
async function openModelSearch() {
  $$('#modelSearchOverlay').classList.remove('hidden');
  $$('#msInput').value = '';
  $$('#msResult').innerHTML = '<div class="ov-note">加载中…</div>';
  try {
    msFees = msFees || await api('/core/fees');
    renderModelSearch('');
    $$('#msInput').focus();
  } catch (err) {
    $$('#msResult').innerHTML = `<div class="ov-tip danger">加载失败：${esc(err.message)}</div>`;
  }
}
function renderModelSearch(q) {
  const kw = (q || '').trim().toLowerCase();
  const rows = [];
  (msFees || []).forEach((c) => (c.models || []).forEach((m) => {
    if (!kw || (m.id || '').toLowerCase().includes(kw) || (c.name || '').toLowerCase().includes(kw)
      || (c.channel || '').toLowerCase().includes(kw)) {
      rows.push({ ch: c.channel, name: c.name, m });
    }
  }));
  if (!rows.length) { $$('#msResult').innerHTML = '<div class="ov-note">没有匹配的模型</div>'; return; }
  $$('#msResult').innerHTML = `<table class="fee-table"><tr><th>模型</th><th>渠道</th><th>输入(¥/k)</th><th>输出(¥/k)</th><th>上下文</th></tr>${rows.slice(0, 300).map((r) => `<tr data-model="${esc(r.m.id)}"><td>${esc(r.m.id)}</td><td><span class="chip" style="color:${chColor(r.ch)}">${esc(r.ch)}</span></td><td>${fmt.yuan(r.m.input)}</td><td>${fmt.yuan(r.m.output)}</td><td>${fmt.int(r.m.context)}</td></tr>`).join('')}</table>`
    + (rows.length > 300 ? `<div class="ov-note">共 ${rows.length} 条，仅显示前 300 条（请输入更具体的关键字）</div>` : '');
}
$$('#btnModelSearch').addEventListener('click', () => safe(openModelSearch()));
$$('#modelSearchClose').addEventListener('click', () => $$('#modelSearchOverlay').classList.add('hidden'));
$$('#modelSearchOverlay').addEventListener('click', (e) => { if (e.target.id === 'modelSearchOverlay') $$('#modelSearchOverlay').classList.add('hidden'); });
$$('#msInput').addEventListener('input', (e) => renderModelSearch(e.target.value));
// 点行 → 复制模型 ID 到剪贴板（旧版是填入请求示例，这里给最直接的动作）
$$('#msResult').addEventListener('click', async (e) => {
  const tr = e.target.closest('tr[data-model]');
  if (!tr) return;
  try { await navigator.clipboard.writeText(tr.dataset.model); toast('已复制 ' + tr.dataset.model, 'ok'); }
  catch (_) { toast(tr.dataset.model); }
});

// ---------- 插件与更新 ----------
function switchSub(sub) {
  $$all('.subtab').forEach((b) => b.classList.toggle('active', b.dataset.sub === sub));
  $$('#subStore').classList.toggle('hidden', sub !== 'store');
  $$('#subInstalled').classList.toggle('hidden', sub !== 'installed');
  $$('#subUpdates').classList.toggle('hidden', sub !== 'updates');
  if (sub === 'store') safe(loadStore());
  if (sub === 'installed') safe(loadInstalled());
  if (sub === 'updates') safe(loadUpdates());
}
$$all('.subtab').forEach((b) => b.addEventListener('click', () => switchSub(b.dataset.sub)));

async function loadStore() {
  // v2（W3-48）：注册表是平铺多文件，一次 tarball 拉全，每个插件自带全部 versions[]，
  // 所以没有「指针详情/按需展开」这回事——首屏就是完整数据。
  const plugins = await api('/gw/plugins/store');
  const cat = plugins.length ? plugins[0] : null;
  let errs = [];
  try { errs = await api('/gw/plugins/store/errors'); } catch (_) { errs = []; }
  $$('#subStore').innerHTML = `
    <div class="pa-group"><input class="ipt" id="storeSearch" placeholder="搜索插件…" style="width:220px">
      <button class="btn small" data-op="refresh-catalog">重新拉清单</button>
      ${cat ? `<span class="bar-label">来源 ${cat.catalog_source || '—'} · ${fmtCatTime(cat.catalog_updated_at)}</span>` : ''}
      ${cat && cat.catalog_error ? `<span class="tooltip-badge warn" title="${cat.catalog_error}">清单拉取失败，显示上次快照</span>` : ''}
      ${errs.length ? `<span class="tooltip-badge danger" id="storeErrs" style="cursor:pointer">${errs.length} 个注册条目有问题</span>` : ''}</div>
    ${errs.length ? `<div class="exit" id="storeErrBox" style="display:none">${errs.map((e) => `<div class="bar-label">${e.file} · ${e.reason}</div>`).join('')}</div>` : ''}
    <div id="storeGrid">${pluginGroupsHTML(plugins, storeCard)}</div>`;
  const eb = $$('#storeErrs');
  if (eb) eb.addEventListener('click', () => { const b = $$('#storeErrBox'); b.style.display = b.style.display === 'none' ? '' : 'none'; });
  $$('#storeSearch').addEventListener('input', (e) => {
    const q = e.target.value.toLowerCase();
    $$all('#storeGrid .plugin-card').forEach((c) => {
      c.style.display = c.textContent.toLowerCase().includes(q) ? '' : 'none';
    });
  });
}

// ---------- 插件分组渲染（插槽制：按能力分组，一个插件可同时出现在多个组） ----------
// 官方内置插件永远排最前：custom-api（模型服务）/ agent（拦截器）；其余按 plugin_id 字典序。
const SLOT_LABEL = { model: '模型服务', hook: '拦截器', dashboard: '仪表盘', settings: '配置界面', tool: '工具', main: '主程序' };
const SLOT_ICON = { model: 'plug', hook: 'shield', dashboard: 'layout', settings: 'settings', tool: 'wrench', main: 'cpu' };
function pluginSlots(p) {
  // 优先用后端推导的 slots；没有（旧数据/商店条目）就从前端可见字段推导。
  if (Array.isArray(p.slots) && p.slots.length) return p.slots;
  const caps = p.capabilities || {};
  const ctl = caps.control || [], conv = caps.conversation || [];
  const s = [];
  if (conv.includes('chat.generate') || ctl.includes('systemone.decide') || ctl.includes('images.generate')) s.push('model');
  if (conv.includes('hook.stream') || conv.includes('request.prepare')) s.push('hook');
  if (p.ui) { if (p.ui.main && p.ui.main.length) s.push('dashboard'); if (p.ui.settings && p.ui.settings.length) s.push('settings'); }
  if (p.tools) s.push('tool');
  return s.length ? s : ['model'];
}
function sortPlugins(list) {
  const pin = (p) => (p.plugin_id === 'custom-api' || p.plugin_id === 'agent' ? 0 : 1);
  return (list || []).slice().sort((a, b) => pin(a) - pin(b)
    || (a.plugin_id < b.plugin_id ? -1 : a.plugin_id > b.plugin_id ? 1 : 0));
}
function pluginGroupsHTML(list, renderCard) {
  const sorted = sortPlugins(list);
  // 按每个插件的第一插槽分组展示（卡片下方列出全部插槽标签）。
  const order = ['model', 'hook', 'dashboard', 'settings', 'tool', 'main'];
  const groups = {};
  for (const p of sorted) {
    const s = pluginSlots(p)[0] || 'model';
    (groups[s] = groups[s] || []).push(p);
  }
  return order.map((s) => {
    const arr = groups[s];
    return arr && arr.length
      ? `<div class="pl-group"><div class="pl-group-title">${SLOT_LABEL[s] || s}<span class="pl-group-n">${arr.length}</span></div><div class="exit">${arr.map(renderCard).join('')}</div></div>`
      : '';
  }).join('');
}

function slotTags(p) {
  return pluginSlots(p).map((s) => `<span class="pl-kind ${s}">${SLOT_LABEL[s] || s}</span>`).join('');
}

function storeCard(p) {
  storeById[p.plugin_id] = p; // 详情弹层直接读内存数据，不发新请求
  const conf = p.conformance && p.conformance.mode;
  return `
      <div class="plugin-card">
        <div class="pl-title">
          <span class="pl-icon" title="${pluginSlots(p).map((s) => SLOT_LABEL[s] || s).join('/')}">${svgIcon(SLOT_ICON[pluginSlots(p)[0]] || 'cpu', 15)}</span>
          <span class="pl-name" title="${esc(p.name)}">${esc(p.name)}</span>
          ${slotTags(p)}
          ${p.status && p.status !== 'verified' ? `<span class="tooltip-badge warn">${p.status === 'official' ? '官方' : '未验证'}</span>` : ''}
          ${p.installable === false ? '<span class="tooltip-badge danger">无可安装版本</span>' : ''}
          ${conf ? `<span class="tooltip-badge ${p.conformance.fail ? 'danger' : 'ok'}" title="契约验证：${p.conformance.mode} 模式，通过 ${p.conformance.pass} / 告警 ${p.conformance.warn || 0} / 失败 ${p.conformance.fail || 0}">验证 ${p.conformance.pass}/${p.conformance.pass + (p.conformance.warn || 0) + (p.conformance.fail || 0)}</span>` : ''}</div>
        <div class="pl-desc" title="${esc(p.description)}">${esc(p.description)}</div>
        <div class="pl-meta">${esc(p.plugin_id)} · ${esc(p.version || '未安装')}${p.latest ? ' → ' + esc(p.latest) : ''}<br>${esc(p.repo || p.source)} · 作者 ${esc(p.author || '—')}</div>
        <div class="pl-actions">
          <button class="btn small" data-detail="${esc(p.plugin_id)}">详情</button>
          ${p.installed
            ? (p.latest && p.version !== p.latest ? `<button class="btn small primary" data-op="upgrade" data-pid="${p.plugin_id}">升级到 ${esc(p.latest)}</button>` : '<button class="btn small" disabled>已安装</button>')
            : (p.installable === false ? '<button class="btn small" disabled>暂不可安装</button>'
              : `<button class="btn small primary" data-op="install" data-pid="${p.plugin_id}">安装${p.latest ? ' ' + esc(p.latest) : ''}</button>`)}
        </div>
      </div>`;
}

// ---------- 插件详情弹层（作者/仓库/平台兼容性/契约验证，W3-60） ----------
const storeById = {};
function openPluginDetail(pid) {
  const p = storeById[pid];
  if (!p) { toast('没有该插件的详情数据', 'err'); return; }
  $$('#pdTitle').textContent = p.name + '（' + pluginSlots(p).map((s) => SLOT_LABEL[s] || s).join('/') + '）';
  const rows = [
    ['插件 ID', `<code>${esc(p.plugin_id)}</code>`],
    ['作者', esc(p.author || '—')],
    ['描述', esc(p.description || '—')],
    ['已安装', p.installed ? `v${esc(p.version)}` : '未安装'],
    ['最新版本', p.latest ? `v${esc(p.latest)}` : '—'],
    ['仓库', p.repo ? `<a href="https://github.com/${esc(p.repo)}" target="_blank" rel="noreferrer">${esc(p.repo)} ${svgIcon('external', 12)}</a>` : '—'],
    ['清单来源', `${esc(p.catalog_source || '—')}${p.catalog_updated_at ? ' · ' + esc(p.catalog_updated_at.slice(0, 10)) : ''}`],
  ];
  // 契约验证结果（conformance）：工具自检的通过/告警/失败计数
  const c = p.conformance || {};
  if (c.mode) {
    rows.push(['契约验证', `<span class="chip ${c.fail ? 'danger' : 'ok'}">${c.fail ? '有失败' : '通过'}</span> 通过 ${c.pass || 0} · 告警 ${c.warn || 0} · 失败 ${c.fail || 0}（${esc(c.mode)}${c.at ? ' · ' + esc(c.at.slice(0, 10)) : ''}）`]);
  } else {
    rows.push(['契约验证', '<span class="ov-note">插件未提供验证结果（可选信息，不影响安装）</span>']);
  }
  // 平台兼容性：versions[] 的 os/arch 组合
  const plats = (p.versions || []).map((v) => `${v.version}${v.os ? ' · ' + v.os + '/' + v.arch : ''}`).join('、');
  rows.push(['平台兼容性', plats ? esc(plats) : '—']);
  // 版本包明细
  const vers = (p.versions || []).map((v) => `<tr><td>${esc(v.version)}</td><td>${esc(v.os || 'any')}/${esc(v.arch || 'any')}</td><td>${esc(v.file)}</td><td>${v.size ? fmtBytes(v.size) : '—'}</td></tr>`).join('');
  $$('#pdBody').innerHTML = `
    <table class="fee-table">${rows.map(([k, v]) => `<tr><td class="pd-k">${k}</td><td>${v}</td></tr>`).join('')}</table>
    ${vers ? `<h4 style="margin:10px 0 4px">版本包</h4><table class="fee-table"><tr><th>版本</th><th>平台</th><th>包</th><th>大小</th></tr>${vers}</table>` : ''}`;
  $$('#pluginDetailOverlay').classList.remove('hidden');
}
$$('#pdClose').addEventListener('click', () => $$('#pluginDetailOverlay').classList.add('hidden'));
$$('#pluginDetailOverlay').addEventListener('click', (e) => { if (e.target.id === 'pluginDetailOverlay') $$('#pluginDetailOverlay').classList.add('hidden'); });

// 清单拉取时间的人话化（只显示日期，够判断「多旧」）
function fmtCatTime(iso) {
  if (!iso) return '清单时间未声明';
  const d = new Date(iso);
  return isNaN(d) ? iso : '清单 ' + d.toLocaleDateString();
}
// 插件商店与已安装列表共用同一套动作处理（install/upgrade/rollback/uninstall）。
// 注：`#subStore` 与 `#subInstalled` 是两个独立容器，旧代码只给前者挂了监听，
// 导致「已安装」里的升级/回滚/卸载按钮是死的。
async function pluginAction(e) {
  const d = e.target.closest('[data-detail]');
  if (d) { openPluginDetail(d.dataset.detail); return; }
  const b = e.target.closest('[data-op]');
  if (!b) return;
  if (b.dataset.op === 'refresh-catalog') {
    try { const r = await api('/gw/registry/refresh', { method: 'POST' }); toast(`${r.message}（${r.plugins} 个插件${r.errors ? ' · ' + r.errors + ' 个条目有问题' : ''}）`, 'ok'); loadStore(); } catch (err) { toast('失败：' + err.message, 'err'); }
    return;
  }
  const { op, pid } = b.dataset;
  if (op === 'uninstall' && !(await confirmBox('卸载插件', `确定卸载 ${pid}？<br><span class="ov-note">已登录的凭据与历史统计会保留，重装后可直接用。</span>`))) return;
  // 版本下拉（若该卡片有）决定装哪个版本；没选就走清单最新
  const sel = $$all(`[data-ver="${pid}"]`)[0];
  const version = sel ? sel.value : '';
  try {
    const r = await api('/gw/plugins/' + op, { method: 'POST', body: JSON.stringify({ plugin_id: pid, version }) });
    toast(r.message || '操作成功', 'ok');
    await loadStore();
    // 安装/卸载后 core 会重扫插件；短暂等待重启就绪，再刷新账号入口。
    setTimeout(() => safe(loadAccounts()), 1200);
  } catch (err) { toast('失败：' + err.message, 'err'); }
}
$$('#subStore').addEventListener('click', pluginAction);
$$('#subInstalled').addEventListener('click', pluginAction);
async function loadInstalled() {
  const plugins = await api('/gw/plugins');
  if (plugins.length === 0) { $$('#subInstalled').innerHTML = '<div class="empty">尚未安装插件</div>'; return; }
  const card = (p) => `
      <div class="plugin-card">
        <div class="pl-title">
          <span class="pl-icon" title="${pluginSlots(p).map((s) => SLOT_LABEL[s] || s).join('/')}">${svgIcon(SLOT_ICON[pluginSlots(p)[0]] || 'cpu', 15)}</span>
          <span class="pl-name" title="${esc(p.name)}">${esc(p.name)}</span>
          ${slotTags(p)}
        </div>
        <div class="pl-meta">${esc(p.plugin_id)} · v${esc(p.version)}</div>
        <div class="pl-actions">
          ${p.version !== p.latest ? `<button class="btn small primary" data-op="upgrade" data-pid="${p.plugin_id}">升级</button>` : ''}
          <button class="btn small" data-op="rollback" data-pid="${p.plugin_id}">回滚</button>
          <button class="btn small danger" data-op="uninstall" data-pid="${p.plugin_id}">卸载</button>
        </div>
      </div>`;
  $$('#subInstalled').innerHTML = pluginGroupsHTML(plugins, card);
}
async function loadUpdates() {
  const u = await api('/gw/updates');
  const gw = u.gateway || {}, core = u.core || {}, job = u.job || {}, cat = u.catalog || {};
  const st = job.state || 'idle';
  const pct = Math.max(0, Math.min(100, job.progress || 0));
  $$('#subUpdates').innerHTML = `
    <div class="exit">
      <div class="fee-card"><h4>ww3-gateway（wild-work3.exe）</h4>
        <div class="pl-meta">当前 v${gw.current} · <span class="tooltip-badge warn">不参与自动升级</span></div>
        <div class="ov-note" style="margin-top:6px">${gw.note || '请整包替换 gateway 可执行文件。'}</div>
        ${gw.release ? `<div class="pl-actions"><a class="btn small" href="${gw.release}" target="_blank" rel="noreferrer">打开 release 页</a></div>` : ''}</div>
      <div class="fee-card"><h4>ww3-core（ww3-core.exe）</h4>
        <div class="pl-meta">当前 v${core.current || '未知'} · 最新 v${core.latest || '未知'}
          ${core.update ? '<span class="tooltip-badge ok">可升级</span>' : ''}
          ${core.version_gate && (core.version_gate.min || core.version_gate.max) ? `<span class="tooltip-badge">需 gateway ${core.version_gate.min || '—'} ~ ${core.version_gate.max || '—'}</span>` : ''}</div>
        ${core.error ? `<div class="ov-note" style="margin-top:6px;color:var(--danger)">清单：${core.error}</div>` : ''}
        ${core.changelog ? `<div class="ov-note" style="margin-top:6px">${core.changelog}</div>` : ''}
        ${st === 'downloading' ? `<div class="bar-chart" style="height:22px;align-items:center;margin:8px 0 0">
            <div class="bar-col" style="height:12px;align-items:stretch"><div class="bar" style="width:${pct}%;height:12px;border-radius:6px"></div></div>
          </div><div class="bar-label">${pct}% · ${fmtBytes(job.downloaded_bytes)}/${fmtBytes(job.total_bytes)} · ${fmtRate(job.rate_bps)} · 源 ${job.source || '—'}</div>` : ''}
        ${st !== 'idle' ? `<div class="bar-label" style="margin-top:4px">${job.message || ''}</div>` : ''}
        <div class="pl-actions">
          ${core.update && st !== 'downloading' ? `<button class="btn small primary" data-tgt="core" data-step="download">下载 ${core.latest}</button>` : ''}
          ${st === 'ready' ? `<button class="btn small primary" data-tgt="core" data-step="apply">应用</button>` : ''}
          ${core.rollback_available || st === 'applied' ? `<button class="btn small" data-tgt="core" data-step="rollback">回滚</button>` : ''}
          <button class="btn small" data-tgt="refresh">重新检查</button>
        </div></div>
      ${cat.source ? `<div class="bar-label">插件清单源 ${cat.source}${cat.fetched_at ? ' · ' + new Date(cat.fetched_at).toLocaleString() : ''}${cat.error ? ' · ' + cat.error : ''}</div>` : ''}
    </div>`;
  // 下载中自动续轮（不自动轮的话面板得手工刷）
  if (st === 'downloading') { clearTimeout(window.__updT); window.__updT = setTimeout(() => safe(loadUpdates), 1200); }
}
function fmtBytes(n) {
  if (!n) return '0 B';
  const u = ['B', 'KB', 'MB', 'GB']; let i = 0, v = n;
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
  return (i ? v.toFixed(1) : Math.round(v)) + ' ' + u[i];
}
function fmtRate(x) { return x ? fmtBytes(x) + '/s' : '—'; }
$$('#subUpdates').addEventListener('click', async (e) => {
  const b = e.target.closest('[data-tgt]');
  if (!b) return;
  try {
    if (b.dataset.tgt === 'refresh') { await api('/gw/updates?refresh=1'); safe(loadUpdates); toast('已重新拉清单', 'ok'); return; }
    const step = b.dataset.step || 'download';
    const r = await api('/gw/updates/' + step, { method: 'POST' });
    toast(r.message || '完成', 'ok');
    loadUpdates();
  } catch (err) { toast('失败：' + err.message, 'err'); }
});

// ---------- 设置（按职责分两段：gateway 接口/安全 + core 业务策略） ----------
// 纯文本 KV 编辑器：`a = b`，`#` 起注释；用于 model_map / reasoning_efforts。
function parseKV(text) {
  const out = {};
  for (const raw of (text || '').split('\n')) {
    const line = raw.trim();
    if (!line || line.startsWith('#')) continue;
    const i = line.indexOf('=');
    if (i <= 0) continue;
    const k = line.slice(0, i).trim(), v = line.slice(i + 1).trim();
    if (k && v) out[k] = v;
  }
  return out;
}
function fmtKV(obj) {
  return Object.entries(obj || {}).map(([k, v]) => `${k} = ${v}`).join('\n');
}
// 降级链：`from = to1,to2`（逗号/顿号分隔多备胎，按顺序尝试）
function parseFallback(text) {
  const out = {};
  for (const raw of (text || '').split('\n')) {
    const line = raw.trim();
    if (!line || line.startsWith('#')) continue;
    const i = line.indexOf('=');
    if (i <= 0) continue;
    const k = line.slice(0, i).trim();
    const v = line.slice(i + 1).split(/[,，]/).map((s) => s.trim()).filter(Boolean);
    if (k && v.length) out[k] = v;
  }
  return out;
}
function fmtFallback(obj) {
  return Object.entries(obj || {}).map(([k, v]) => `${k} = ${(v || []).join(', ')}`).join('\n');
}
function splitListen(s) {
  const v = (s || '').trim(), i = v.lastIndexOf(':');
  if (i <= 0) return { host: '127.0.0.1', port: 7863 };
  return { host: v.slice(0, i), port: Number(v.slice(i + 1)) || 7863 };
}

let checkinTimes = [];
function renderCheckins() {
  $$('#checkinList').innerHTML = checkinTimes.length
    ? checkinTimes.map((t, i) => `<span class="time-chip">${t}<span class="x" data-i="${i}">✕</span></span>`).join('')
    : '<span class="hint">（无）</span>';
}
function updateListenRisk(adminSet) {
  const host = $$('#setHost').value === '__custom__' ? $$('#setHostCustom').value.trim() : $$('#setHost').value;
  const loopback = ['127.0.0.1', 'localhost', '::1'].includes(host);
  $$('#listenRiskTip').hidden = loopback || adminSet || !!$$('#setAdminPass').value.trim();
}

$$('#btnSettings').addEventListener('click', async () => {
  const embedded = window.self !== window.top;
  // 设置页只需要渠道清单（填默认渠道下拉）与 core 配置。
  // 之前打 /core/state：它会连带返回 accounts + plugins + 每个插件的 config.schema，
  // 而后两项对设置页毫无用处，却是整份响应里最贵的部分（W3-76）。
  const [g, chans, c] = await Promise.all([
    embedded ? null : api('/gw/state'),
    api('/core/channels'),
    api('/core/config'),
  ]);
  // ① 接口与鉴权（gateway）
  if (g) {
    const li = splitListen(g.listen_config || g.listen || '127.0.0.1:7863');
  if (['127.0.0.1', '0.0.0.0'].includes(li.host)) { $$('#setHost').value = li.host; $$('#setHostCustom').value = ''; }
  else { $$('#setHost').value = '__custom__'; $$('#setHostCustom').value = li.host; }
  $$('#setHostCustomRow').hidden = $$('#setHost').value !== '__custom__';
  $$('#setPort').value = li.port;
  $$('#setApiKey').value = g.api_key || '';
  $$('#setAdminPass').value = '';
  $$('#setAdminPass').placeholder = g.admin_password_set ? '已设置（留空则不修改）' : '未设置（面板免登录）';
  $$('#setAutostart').checked = !!g.autostart;
    updateListenRisk(!!g.admin_password_set);
  }
  // ② 模型路由
  const def = $$('#setDefaultChannel');
  def.innerHTML = (chans || []).map((ch) => `<option value="${ch.channel_id}" ${ch.channel_id === c.default_channel ? 'selected' : ''}>${ch.display_name}</option>`).join('') || '<option value="">（无渠道）</option>'; // default_channel 来自 /core/config（/core/channels 是裸数组，不带它）
  $$('#setMaxTok').value = (c.compat && c.compat.max_tokens_cap) || 0;
  $$('#setModelMap').value = fmtKV((c.compat && c.compat.model_map) || {});
  $$('#mapSummary').textContent = Object.keys((c.compat && c.compat.model_map) || {}).length ? `已配置 ${Object.keys(c.compat.model_map).length} 条映射` : '未配置映射（客户端可直接用 渠道ID/模型名）';
  // ③ 签到与开关
  checkinTimes = (c.checkin_times || []).slice(); renderCheckins();
  $$('#setLoopGuard').checked = !!c.loop_guard;
  // ④ 备用通道 / ⑤ 降级链 / ⑥ 思考强度 / ⑦ 规则覆盖
  $$('#setProxy').value = c.proxy || '';
  $$('#setProxyEnabled').checked = !!c.proxy_enabled;
  $$('#setFallback').value = fmtFallback(c.model_fallback || {});
  $$('#setEfforts').value = fmtKV(c.reasoning_efforts || {});
  await loadRulesEditor();
  $$('#settingsOverlay').classList.remove('hidden');
});

// ---------- 规则段编辑（W3-35） ----------
// 只展示「用户覆盖段」（config.json 里 rules 段本身），不展开默认集：
// 默认规则会随版本演进，把生效结果回写会让旧副本永久钉住当前默认。
let rulesUserText = '';
// canon 稳定序列化：递归按键名排序。
// 必须排序——defaults 来自内嵌 JSON 文件（键序即书写顺序），effective 是 Go 对 map 序列化的结果
// （字母序），直接 JSON.stringify 对比会把**每一条**都当成「被用户改过」。
function canon(v) {
  if (Array.isArray(v)) return v.map(canon);
  if (v && typeof v === 'object') {
    const o = {};
    for (const k of Object.keys(v).sort()) o[k] = canon(v[k]);
    return o;
  }
  return v;
}
// canonRule 补全零值再比对：Go 侧序列化带 omitempty，空串字段（典型是 replacement:""）
// 在 effective 里直接缺席，而 defaults 的 JSON 里写的是显式空串——两者语义相同，不能算「被改过」。
function canonRule(r) {
  return JSON.stringify(canon({
    kind: r.kind || '', jsonpath: r.jsonpath || '', regex: r.regex || '',
    replacement: r.replacement || '', anchor: r.anchor || '', order: r.order || 0,
    scope: { channels: (r.scope || {}).channels || [], roles: (r.scope || {}).roles || [] },
  }));
}
async function loadRulesEditor() {
  try {
    const r = await api('/core/config/rules');
    const eff = (r.effective && r.effective.rules) || {};
    const defs = (r.defaults && r.defaults.rules) || {};
    // effective 与 defaults 逐条对比，差异项视为用户覆盖（仅用于回显提示，不当作权威）
    const over = {};
    for (const [id, rule] of Object.entries(eff)) {
      if (!defs[id] || canonRule(defs[id]) !== canonRule(rule)) over[id] = rule;
    }
    for (const id of Object.keys(defs)) if (!eff[id]) over[id] = {}; // 被删的默认规则
    rulesUserText = Object.keys(over).length ? JSON.stringify({ rules: over }, null, 2) : '';
    $$('#setRules').value = rulesUserText;
    $$('#rulesSummary').textContent = `生效 ${Object.keys(eff).length} 条 / 默认 ${Object.keys(defs).length} 条 / 覆盖 ${Object.keys(over).length} 项`;
  } catch (err) {
    $$('#rulesSummary').textContent = '规则段读取失败：' + err.message;
  }
}
$$('#btnRulesReload').addEventListener('click', loadRulesEditor);
$$('#setHost').addEventListener('change', () => {
  $$('#setHostCustomRow').hidden = $$('#setHost').value !== '__custom__';
  updateListenRisk(false);
});
$$('#setHostCustom').addEventListener('input', () => updateListenRisk(false));
$$('#setAdminPass').addEventListener('input', () => updateListenRisk(false));
$$('#btnAddCheckin').addEventListener('click', () => {
  const t = $$('#checkinNew').value;
  if (t && !checkinTimes.includes(t)) { checkinTimes.push(t); checkinTimes.sort(); renderCheckins(); saveCoreSetting('checkin_times', checkinTimes.slice()); }
});
$$('#checkinList').addEventListener('click', (e) => {
  const i = e.target && e.target.dataset && e.target.dataset.i;
  if (i === undefined) return;
  checkinTimes.splice(Number(i), 1); renderCheckins(); saveCoreSetting('checkin_times', checkinTimes.slice());
});
$$('#setCancel').addEventListener('click', () => $$('#settingsOverlay').classList.add('hidden'));
$$('#btnClearAdminPass').addEventListener('click', async () => {
  if (!(await confirmBox('清除管理口令', '清除后面板将不再要求登录（仅限监听 127.0.0.1 时安全）。继续？'))) return;
  try { await api('/gw/config', { method: 'PUT', body: JSON.stringify({ admin_password: '' }) }); toast('管理口令已清除', 'ok'); $$('#adminLoginOverlay').classList.add('hidden'); loadTopbar(); }
  catch (err) { toast('清除失败：' + err.message, 'err'); }
});
$$('#btnAdminLogout').addEventListener('click', async () => {
  try { await api('/gw/logout', { method: 'POST' }); location.reload(); } catch (err) { toast(err.message, 'err'); }
});
// Serialize partial updates so rapid edits never overwrite a later value.
let coreSaveQueue = Promise.resolve();
function saveCoreSetting(key, value) {
  coreSaveQueue = coreSaveQueue.catch(() => {}).then(async () => {
    try {
      await api('/core/config', { method: 'PUT', body: JSON.stringify({ [key]: value }) });
      toast('设置已保存', 'ok');
    } catch (err) { toast('保存失败：' + err.message, 'err'); throw err; }
  });
  return coreSaveQueue;
}
const coreFields = {
  setDefaultChannel: ['default_channel', el => el.value],
  setMaxTok: ['compat', el => ({ max_tokens_cap: Number(el.value || 0) })],
  setModelMap: ['compat', el => ({ model_map: parseKV(el.value) })],
  setLoopGuard: ['loop_guard', el => el.checked],
  setProxy: ['proxy', el => el.value.trim()],
  setProxyEnabled: ['proxy_enabled', el => el.checked],
  setFallback: ['model_fallback', el => parseFallback(el.value)],
  setEfforts: ['reasoning_efforts', el => parseKV(el.value)],
};
// compat is a nested config object: send both values to avoid replacing its sibling.
for (const [id, [key, extract]] of Object.entries(coreFields)) {
  const el = $$('#' + id);
  el.addEventListener(el.matches('select, input[type=checkbox]') ? 'change' : 'blur', () => {
    let value = extract(el);
    if (key === 'compat') value = {
      max_tokens_cap: Number($$('#setMaxTok').value || 0), model_map: parseKV($$('#setModelMap').value),
    };
    saveCoreSetting(key, value);
  });
}
$$('#setRules').addEventListener('blur', async () => {
  const text = $$('#setRules').value.trim();
  if (text === rulesUserText.trim()) return;
  let parsed;
  try { parsed = text ? JSON.parse(text) : null; }
  catch (err) { toast('规则段不是合法 JSON：' + err.message, 'err'); return; }
  try {
    await api('/core/config/rules', { method: 'PUT', body: JSON.stringify(parsed) });
    rulesUserText = text;
    await api('/gw/rules/reload', { method: 'POST' });
    toast('规则已保存', 'ok');
  } catch (err) { toast('规则保存失败：' + err.message, 'err'); }
});
$$('#setSave').addEventListener('click', async () => {
  const embedded = window.self !== window.top;
  let gwBody;
  if (!embedded) {
    let host = $$('#setHost').value;
    if (host === '__custom__') host = $$('#setHostCustom').value.trim();
    if (!host) { toast('请填写监听主机', 'err'); return; }
    gwBody = { listen: `${host}:${$$('#setPort').value || 7863}`, api_key: $$('#setApiKey').value, autostart: $$('#setAutostart').checked };
    const ap = $$('#setAdminPass').value;
    if (ap) gwBody.admin_password = ap;
  }
  try {
    if (gwBody) await api('/gw/config', { method: 'PUT', body: JSON.stringify(gwBody) });
    $$('#settingsOverlay').classList.add('hidden');
    toast('接口设置已保存（监听地址变更需重启生效）', 'ok');
    loadTopbar();
  } catch (err) { toast('保存失败：' + err.message, 'err'); }
});

// ---------- 使用说明与风险声明 ----------
const HELP_HTML = `
  <div class="help-content">
    <h4>基本用法</h4>
    <ol>
      <li>在「插件管理」安装渠道插件；账号管理页会自动出现该插件声明的渠道按钮。需要 API Key 的渠道点击按钮填写配置，其他渠道点击按钮开始登录。</li>
      <li>添加账号在账号页点击对应渠道按钮，按插件 <code>auth.methods</code> 返回的范式登录（浏览器、设备码、回调粘贴或凭据导入）；自定义模型填写配置即可。</li>
      <li>把客户端的 <b>Base URL</b> 设为顶部显示的 OpenAI 接口地址，<b>API Key</b> 用顶部显示的值。</li>
      <li>可在「设置」中修改监听地址、API-Key、管理口令与开机自启；管理口令启用后本面板需要登录。</li>
    </ol>
    <h4 class="risk">风险声明</h4>
    <ul>
      <li>本工具默认仅在本机 <code>127.0.0.1</code> 提供聚合服务；账户凭据保存在各插件私有目录，管理口令与 API Key 属敏感信息，请勿泄露。</li>
      <li>各渠道账号由用户自行获取，使用须遵守对应服务条款；因滥用导致的封号/限流风险由使用者自负。</li>
      <li>请勿对上游服务做批量/穷举探测，避免触发风控。</li>
    </ul>
  </div>`;
$$('#btnHelp').addEventListener('click', () => { $$('#helpBody').innerHTML = HELP_HTML; $$('#helpOverlay').classList.remove('hidden'); });
$$('#helpClose').addEventListener('click', () => $$('#helpOverlay').classList.add('hidden'));

// ---------- 管理面板登录（gateway 管理口令） ----------
function showAdminLogin() {
  const ov = $$('#adminLoginOverlay');
  if (ov.classList.contains('hidden')) {
    $$('#adminErr').classList.add('hidden');
    $$('#adminPass').value = '';
    ov.classList.remove('hidden');
    setTimeout(() => $$('#adminPass').focus(), 60);
  }
}
async function adminLogin() {
  try {
    await api('/gw/login', { method: 'POST', body: JSON.stringify({ password: $$('#adminPass').value }) });
    $$('#adminLoginOverlay').classList.add('hidden');
    await startApp();
  } catch (err) { $$('#adminErr').textContent = err.message; $$('#adminErr').classList.remove('hidden'); }
}
$$('#adminLoginBtn').addEventListener('click', adminLogin);
$$('#adminPass').addEventListener('keydown', (e) => { if (e.key === 'Enter') adminLogin(); });
$$('#btnAbout').addEventListener('click', () => {
  api('/gw/version').then((v) => {
    $$('#aboutBody').innerHTML = `<div class="ov-info">wild-work3 本地网关<br>gateway v${v.gateway} · core v${v.core} · IPC 协议 v${v.protocol}</div>`;
    $$('#aboutOverlay').classList.remove('hidden');
  });
});
$$('#aboutClose').addEventListener('click', () => $$('#aboutOverlay').classList.add('hidden'));

// ---------- 登录授权（authflow 六范式驱动，见 protocol/docs/AUTH_FLOW.md） ----------
// core 不认渠道，只按 method.type 决定 UI：device_poll/loopback_callback/cdp_capture 需要轮询，
// 只有 loopback_callback 才有「粘贴回调地址」兜底（跨机场景）。
const loginOv = $$('#loginOverlay');
let lc = { channel: null, pluginID: null, flow: null, timer: null, method: null, terminal: false };

function loginReset() {
  if (lc.timer) { clearInterval(lc.timer); lc.timer = null; }
  lc = { channel: lc.channel, pluginID: lc.pluginID, flow: null, timer: null, method: null, terminal: false };
  $$('#loBody').innerHTML = '';
  $$('#loSubmit').hidden = true;
  $$('#loStart').hidden = false;
  $$('#loStart').textContent = '开始登录';
  $$('#loStart').disabled = false;
}

async function openLoginWizard(target) {
  lc.channel = typeof target === 'string' ? target : null;
  lc.pluginID = typeof target === 'string' ? null : target.pluginID;
  loginReset();
  $$('#loTitle').textContent = '登录账号 — ' + (lc.channel || lc.pluginID);
  loginOv.classList.remove('hidden');
  let res;
  try { res = await api(lc.pluginID
    ? '/core/auth/methods?plugin_id=' + encodeURIComponent(lc.pluginID)
    : '/core/auth/methods?channel=' + encodeURIComponent(lc.channel)); }
  catch (err) { $$('#loBody').innerHTML = `<div class="ov-tip">${err.message}</div>`; return; }
  const methods = res.methods || [];
  if (methods.length === 0) {
    $$('#loBody').innerHTML = '<div class="ov-tip">该目标未声明登录方式。</div>';
    $$('#loStart').hidden = true;
    return;
  }
  lc.methods = methods;
  lc.method = methods.find((m) => m.default) || methods[0];
  renderLoginMethods(res);
}

// renderLoginMethods 渲染方式选择。
//
// 字段输入框**不在这里渲染**：renderLoginFlow 会按 auth.begin 返回的 fields 渲染。
// （W3-75 修的真 bug：这里曾经也渲染一个 `<div id="lf">`，与 renderLoginFlow 的那个
// 同 id ⇒ 页面上出现两组相同的输入框，而 collectForm('lf') 只取**第一个**（空的那个），
// 导致用户填完点提交时送上去的是空值，表现为「输入了却没生效」。）
function renderLoginMethods(res) {
  const ms = lc.methods;
  const sel = lc.method;
  $$('#loBody').innerHTML = `
    ${res.note ? `<div class="ov-note">${res.note}</div>` : ''}
    ${ms.length > 1 ? `<div class="exit" id="lmGrid">${ms.map((m) => `
      <div class="plugin-card" data-mid="${m.id}" style="cursor:pointer;${m.id === sel.id ? 'border-color:var(--primary)' : ''}">
        <div class="pl-title">${m.label || m.id}</div>
        <div class="pl-desc">${m.description || ''}</div>
        <div class="pl-caps">${m.type}${m.region ? ' · ' + m.region : ''}</div>
      </div>`).join('')}</div>` : `<div class="ov-note">方式：<b>${sel.label || sel.id}</b>（${sel.type}）${sel.description ? ' — ' + sel.description : ''}</div>`}
    <div id="loStatus" class="ov-tip"></div>
    <div id="loActions"></div>`;
  const grid = $$('#lmGrid');
  if (grid) grid.querySelectorAll('[data-mid]').forEach((c) => c.addEventListener('click', () => {
    lc.method = ms.find((m) => m.id === c.dataset.mid);
    renderLoginMethods(res);
  }));
  // 无需登录的方式（type=none）直接给按钮，不让用户白点一次「开始登录」去猜
  if (sel && sel.type === 'none') {
    loginStatus('<div class="ov-tip">该方式无需凭据，点「开始登录」即注册账号。</div>');
  }
}

function loginStatus(html) { const el = $$('#loStatus'); if (el) el.innerHTML = html; }

// doBegin 发起登录；按范式渲染后续交互
function loginBegin() {
  const m = lc.method;
  // begin 阶段不再送 values：字段输入框由 renderLoginFlow 渲染，用户填完走 finish 提交。
  // （此前在这里 collectForm('lf')，而 #lf 要么不存在、要么是 renderLoginMethods 留下的空壳，
  // 真正渲染的输入框根本还没出现在 DOM 里。）
  const body = { ...(lc.pluginID ? { plugin_id: lc.pluginID } : { channel_id: lc.channel }), method: m.id, region: m.region || '' };
  $$('#loStart').disabled = true;
  return api('/core/auth/begin', { method: 'POST', body: JSON.stringify(body) })
    .then((br) => {
      lc.flow = br.flow_id;
      lc.terminal = false;
      renderLoginFlow(br);
      schedulePoll(br.next_poll_ms || 2000);
    })
    .catch((err) => loginStatus('发起失败：' + err.message))
    .finally(() => { $$('#loStart').disabled = false; });
}

function renderLoginFlow(br) {
  lc.type = br.type;
  const parts = [];
  if (br.auth_url) {
    parts.push(`<div class="frow">登录地址：<a href="${br.auth_url}" target="_blank" rel="noreferrer">${br.auth_url}</a>
      <button class="btn small" id="loOpen">打开</button></div>`);
  }
  if (br.user_code) parts.push(`<div class="frow">用户码：<b>${br.user_code}</b>${br.verification_uri ? ` （在 ${br.verification_uri} 输入）` : ''}</div>`);
  if (br.debug_port) parts.push(`<div class="frow">浏览器调试端口：${br.debug_port}（仅本机 127.0.0.1）</div>`);
  if (br.prompt) parts.push(`<div class="ov-note">${br.prompt}</div>`);
  // 只有 loopback_callback 才有回调地址与粘贴兜底
  if (br.callback_url) parts.push(`<div class="frow">本地回调：${br.callback_url}</div>`);
  // form 型（用户填 Cookie / API Key）：字段由插件声明，core 搬运；W3-73 前这里完全没有输入框
  const fields = br.fields || {};
  const isForm = Object.keys(fields).length > 0;
  if (isForm) parts.push(`<div id="lf">${schemaForm({ properties: fields }, {}, 'lf_')}</div>`);
  if (br.can_paste_callback) {
    parts.push(`<label class="frow">跨机登录：把浏览器跳转后的完整地址粘贴到这里
      <input class="ipt" id="loCallback" placeholder="http://127.0.0.1:xxxxx/callback?code=..."></label>`);
    $$('#loSubmit').hidden = false;
    $$('#loSubmit').textContent = '提交回调';
  } else if (isForm) {
    // form 型：提交表单（走 auth.finish 的 values），不再只看 can_paste_callback
    $$('#loSubmit').hidden = false;
    $$('#loSubmit').textContent = '提交凭据';
  } else {
    $$('#loSubmit').hidden = true;
  }
  $$('#loStart').hidden = true;
  loginStatus(parts.join('') + `<div id="loStateLine"></div>`);
  const open = $$('#loOpen');
  if (open) open.addEventListener('click', () => window.open(br.auth_url, '_blank'));
}

function schedulePoll(ms) {
  if (lc.timer) clearInterval(lc.timer);
  lc.timer = setInterval(() => loginPoll().catch(() => {}), Math.max(1000, ms));
}

// loginDone 登录成功后的统一收尾：提示 + 关弹层 + 刷新数据。
//
// 三处入口（form 型 finish 同步返回、轮询到 success、none 型 begin 即成功）
// 必须都走这里：否则会出现「一个入口关弹层、另一个入口弹层停在 success」的不一致，
// 用户会以为没成功而反复点提交。
function loginDone(nick) {
  if (lc.timer) { clearInterval(lc.timer); lc.timer = null; }
  lc.terminal = true;
  toast(nick ? `登录成功：${nick}` : '登录成功', 'ok');
  loginOv.classList.add('hidden');
  loadAccounts();
  loadChannels();
}

async function loginPoll() {
  if (!lc.flow || lc.terminal) return;
  const st = await api('/core/auth/status', { method: 'POST', body: JSON.stringify({ flow_id: lc.flow }) });
  const line = $$('#loStateLine');
  const acct = st.account ? ` · ${st.account.nickname || st.account.uid}` : '';
  if (line) line.innerHTML = `<div class="ov-tip">状态：${st.state}${st.hint ? ' — ' + st.hint : ''}${acct}</div>`;
  if (['success', 'failed', 'expired', 'cancelled'].includes(st.state)) {
    lc.terminal = true;
    if (lc.timer) { clearInterval(lc.timer); lc.timer = null; }
    $$('#loSubmit').hidden = true;
    $$('#loStart').hidden = st.state === 'success';
    // 成功：直接走统一收尾（toast + 关弹层），不把用户留在「状态：success」的弹层里
    if (st.state === 'success') { loginDone(st.account && (st.account.nickname || st.account.uid)); return; }
    if (st.error) loginStatus(`<div class="ov-tip danger">${st.error.message || st.error.kind}</div>`);
  }
}

async function loginFinish() {
  // 两条路：loopback 的「粘贴回调地址」或 form 型的「提交表单字段」（W3-73）
  const cb = $$('#loCallback');
  const body = { flow_id: lc.flow };
  if (cb && cb.value.trim()) body.callback_url = cb.value.trim();
  // 只有真渲染了表单才收值；且过滤掉全空的字段（空串/未填）
  if ($$('#lf')) {
    const vals = collectForm('lf');
    const filled = Object.fromEntries(Object.entries(vals).filter(([, v]) => v !== '' && v != null));
    if (Object.keys(filled).length > 0) body.values = filled;
  }
  if (!body.callback_url && !body.values) { toast('请先填写表单或粘贴回调地址', 'warn'); return; }
  const btn = $$('#loSubmit');
  if (btn) btn.disabled = true;   // 防连点：验活要出网，连点会并发多个 flow
  try {
    const st = await api('/core/auth/finish', { method: 'POST', body: JSON.stringify(body) });
    // 成功：toast + 关弹层（用户要求：不要停在弹层里让人以为还没成）
    if (st.state === 'success') { loginDone(st.account && (st.account.nickname || st.account.uid)); return; }
    if (st.error) loginStatus(`<div class="ov-tip danger">${st.error.message || st.error.kind}</div>`);
    else loginStatus(`<div class="ov-tip">状态：${st.state}${st.hint ? ' — ' + st.hint : ''}</div>`);
  } catch (err) { toast('提交失败：' + err.message, 'err'); }
  finally { if (btn) btn.disabled = false; }
}

$$('#loStart').addEventListener('click', loginBegin);
$$('#loSubmit').addEventListener('click', loginFinish);
$$('#loCancel').addEventListener('click', async () => {
  if (lc.flow && !lc.terminal) { try { await api('/core/auth/cancel', { method: 'POST', body: JSON.stringify({ flow_id: lc.flow }) }); } catch (_) {} }
  if (lc.timer) { clearInterval(lc.timer); lc.timer = null; }
  loginOv.classList.add('hidden');
});

// ---------- 主题（模式 × 强调色，localStorage 持久化，head 内联脚本已先应用避免闪烁） ----------
const THEME_KEY = 'ww3.theme';
const THEME = {
  mode: 'auto', // dark | light | auto
  accent: 'blue',
  accents: [
    { id: 'blue', name: '湛蓝', color: '#5B8FF9' },
    { id: 'violet', name: '暮紫', color: '#9254DE' },
    { id: 'green', name: '翠绿', color: '#2FB344' },
    { id: 'cyan', name: '青碧', color: '#13A8C2' },
    { id: 'orange', name: '琥珀', color: '#F5822B' },
    { id: 'rose', name: '樱粉', color: '#EB2F96' },
    { id: 'slate', name: '石墨', color: '#7C8798' },
  ],
};
function loadThemePref() {
  try {
    const t = JSON.parse(localStorage.getItem(THEME_KEY) || '{}');
    THEME.mode = t.mode || 'auto';
    THEME.accent = t.accent || 'blue';
  } catch (_) { /* 忽略损坏的本地配置，回退默认 */ }
}
function saveThemePref() {
  try { localStorage.setItem(THEME_KEY, JSON.stringify({ mode: THEME.mode, accent: THEME.accent })); } catch (_) {}
}
// auto 模式解析：系统偏好亮色则用亮色，否则深色
function themeIsDark() {
  return THEME.mode === 'dark' || (THEME.mode === 'auto' && !window.matchMedia('(prefers-color-scheme: light)').matches);
}
function applyTheme() {
  const el = document.documentElement;
  el.setAttribute('data-mode', themeIsDark() ? 'dark' : 'light');
  el.setAttribute('data-accent', THEME.accent);
}
function setTheme(patch) {
  Object.assign(THEME, patch);
  applyTheme(); saveThemePref(); renderThemeOverlay();
}
function renderThemeOverlay() {
  const seg = $$('#themeMode');
  if (!seg) return;
  $$all('#themeMode .seg-btn').forEach((b) => b.classList.toggle('active', b.dataset.mode === THEME.mode));
  $$('#themeAccents').innerHTML = THEME.accents.map((a) => `
    <div class="theme-swatch ${a.id === THEME.accent ? 'active' : ''}" data-accent="${a.id}" title="${a.name}">
      <span class="dot" style="background:${a.color}"></span><span>${a.name}</span>
    </div>`).join('');
}
$$('#themeMode').addEventListener('click', (e) => {
  const b = e.target.closest('.seg-btn');
  if (b) setTheme({ mode: b.dataset.mode });
});
$$('#themeAccents').addEventListener('click', (e) => {
  const s = e.target.closest('.theme-swatch');
  if (s) setTheme({ accent: s.dataset.accent });
});
$$('#btnTheme').addEventListener('click', () => { renderThemeOverlay(); $$('#themeOverlay').classList.remove('hidden'); });
$$('#themeClose').addEventListener('click', () => $$('#themeOverlay').classList.add('hidden'));
// auto 模式下跟随系统深浅色变化
window.matchMedia('(prefers-color-scheme: light)').addEventListener('change', () => { if (THEME.mode === 'auto') applyTheme(); });
// 嵌入宿主时的主题同步：主题由宿主持有（写同一份 localStorage），本页只跟随。
// storage 事件同源自动广播（宿主改值即触发）；message 是宿主给跳 origin 插件页广播的同一条消息，这里也接。
// 不接这两条会出现「宿主切了暗色，iframe 里的 core 页还是亮色」。
function applyThemeFromStore() {
  try {
    const t = JSON.parse(localStorage.getItem(THEME_KEY) || '{}');
    THEME.mode = t.mode || 'auto';
    THEME.accent = t.accent || 'blue';
  } catch (_) { /* 读不到就保持当前 */ }
  applyTheme();
}
window.addEventListener('storage', (e) => { if (!e.key || e.key === THEME_KEY) applyThemeFromStore(); });
window.addEventListener('message', (ev) => {
  const d = ev.data || {};
  if (d.type === 'ww3-theme') {
    THEME.mode = d.mode || 'auto';
    THEME.accent = d.accent || 'blue';
    applyTheme();
  }
});

// ---------- 启动 ----------
// 除主题外，先查 gateway 会话：启用了管理口令且未登录时先显示登录框。
async function startApp() {
  syncAcctViewSeg();          // 视图切换高亮按 localStorage 恢复（默认卡片）
  await loadTopbar();
  await loadAccounts();
  // iframe 内按 hash 路由进入对应 tab（父宿主拆分页面时用）；无 hash 时默认账号页。
  if (location.hash) routeFromHash(); else switchTab('accounts');
}
(async function init() {
  loadThemePref();
  applyTheme();
  try {
    const s = await api('/gw/session');
    if (s.required && !s.authenticated) { showAdminLogin(); return; }
  } catch (e) {
    // 兜底：正常经 gateway 进来时 /gw/session 一定存在。失败说明当前 origin 不是 gateway
    // （最常见＝浏览器直接开了 core 的端口，面板能渲染但 /gw/*、/core/* 全 404）。
    // core 侧已在入口返回提示页，这里只给已缓存旧页面的情况留一句可读提示，然后照旧继续。
    if (!/需要管理口令/.test(e.message)) {
      toast('后端接口不可达（' + e.message + '）：请确认访问的是 gateway 端口，而不是 core 端口', 'err');
    }
  }
  await startApp();
})();