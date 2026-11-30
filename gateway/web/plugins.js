// gateway 插件管理页（独立 iframe 页面，经 /gw/ui/plugins.html 加载）。
//
// 与 core 面板里的同名页是两套：本页是生产入口（宿主导航「插件管理」），
// 数据源是 /gw/*（注册表 + 安装树 + 更新），core 那份走 /core/*（运行时视图）。
const $$ = (sel) => document.querySelector(sel);
const $$all = (sel) => Array.from(document.querySelectorAll(sel));
async function api(path, opts = {}) {
  const r = await fetch(path, { headers: { 'Content-Type': 'application/json' }, credentials: 'same-origin', ...opts });
  if (r.status === 401) { parent.postMessage({ type: 'ww3-auth' }, '*'); throw new Error('需要管理口令'); }
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(data.error || path + ' 请求失败');
  return data;
}
function esc(s) { return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c])); }
// 提示与登录交给宿主（本页在 iframe 内，宿主才有 toast 容器与登录弹层）
function toast(msg, kind) { parent.postMessage({ type: 'ww3-toast', msg, kind }, '*'); }

// 插槽标签（W3-71：插件不再分类，按注册的插槽分组——与 core 面板 SLOT_LABEL 同一口径）
const SLOT_LABEL = { model: '模型服务', hook: '拦截器', dashboard: '仪表盘', settings: '配置界面', tool: '工具', main: '主程序', plugin: '插件' };
const OS_LABEL = { windows: 'Windows', linux: 'Linux', darwin: 'macOS', '': '通用' };
// 单色线性图标（feather 风格），与 core 面板同一套；不用 emoji，避免风格混杂
const SVG_PATHS = {
  plug: '<path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/><polyline points="3.27 6.96 12 12.01 20.73 6.96"/><line x1="12" y1="22.08" x2="12" y2="12"/>',
  shield: '<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/>',
  cpu: '<rect x="4" y="4" width="16" height="16" rx="2"/><rect x="9" y="9" width="6" height="6"/><line x1="9" y1="1" x2="9" y2="4"/><line x1="15" y1="1" x2="15" y2="4"/><line x1="9" y1="20" x2="9" y2="23"/><line x1="15" y1="20" x2="15" y2="23"/><line x1="20" y1="9" x2="23" y2="9"/><line x1="20" y1="14" x2="23" y2="14"/><line x1="1" y1="9" x2="4" y2="9"/><line x1="1" y1="14" x2="4" y2="14"/>',
  external: '<path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/><polyline points="15 3 21 3 21 9"/><line x1="10" y1="14" x2="21" y2="3"/>',
  warn: '<path d="M10.29 3.86L1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z"/><line x1="12" y1="9" x2="12" y2="13"/><line x1="12" y1="17" x2="12.01" y2="17"/>',
};
const SLOT_ICON = { model: 'plug', hook: 'shield', dashboard: 'cpu', settings: 'cpu', tool: 'cpu', main: 'cpu' };
function svgIcon(name, size = 15) {
  return `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${SVG_PATHS[name] || ''}</svg>`;
}

// 官方内置钉在各自类别最前（与 core 面板同口径），其余按插件 ID 字典序。
function sortPlugins(list) {
  const pin = (p) => (p.plugin_id === 'custom-api' || p.plugin_id === 'agent' ? 0 : 1);
  return (list || []).slice().sort((a, b) => pin(a) - pin(b) || (a.plugin_id < b.plugin_id ? -1 : 1));
}
// 按插槽分组（W3-71）。同一插件可由能力声明注册到多个插槽；分组按「首个插槽」归位，
// 卡片上仍列出全部插槽标签（与 core 面板 pluginGroupsHTML 同一口径）。
function pluginSlots(p) {
  if (Array.isArray(p.slots) && p.slots.length) return p.slots;
  const caps = p.capabilities || {};
  const ctl = caps.control || [], conv = caps.conversation || [];
  const s = [];
  if (conv.includes('chat.generate') || ctl.includes('systemone.decide') || ctl.includes('images.generate')) s.push('model');
  if (conv.includes('hook.stream') || conv.includes('request.prepare')) s.push('hook');
  if (s.length) return s;
  // 主程序条目（type=main）不进商店，这里只做兜底显示
  return p.type === 'main' ? ['main'] : ['plugin'];
}
function groupsHTML(list, renderCard) {
  const sorted = sortPlugins(list);
  const order = ['model', 'hook', 'dashboard', 'settings', 'tool', 'plugin'];
  const groups = {};
  for (const p of sorted) {
    const s = pluginSlots(p)[0] || 'plugin';
    (groups[s] = groups[s] || []).push(p);
  }
  return order.map((s) => {
    const arr = groups[s];
    return arr && arr.length
      ? `<div class="pl-group-title">${SLOT_LABEL[s] || s}（${arr.length}）</div><div class="pl-grid">${arr.map(renderCard).join('')}</div>`
      : '';
  }).join('');
}
function slotTags(p) {
  return pluginSlots(p).map((s) => `<span class="pl-title-tag ${esc(s)}">${esc(SLOT_LABEL[s] || s)}</span>`).join('');
}

// capCount 兼容两种能力形状：注册表是 {control:[],conversation:[]}，安装视图是 []。
function capCount(caps) {
  if (Array.isArray(caps)) return caps.length;
  if (caps && typeof caps === 'object') {
    return Object.keys(caps).reduce((n, k) => n + (Array.isArray(caps[k]) ? caps[k].length : 0), 0);
  }
  return 0;
}
function capChips(caps) {
  if (Array.isArray(caps)) return `<div class="cap-chips">${caps.map((c) => `<span>${esc(c)}</span>`).join('') || '—'}</div>`;
  if (caps && typeof caps === 'object' && Object.keys(caps).length) {
    return Object.keys(caps).map((k) => {
      const arr = Array.isArray(caps[k]) ? caps[k] : [];
      return `<div style="margin:4px 0"><div class="bar-label" style="color:var(--muted);font-size:12px">${esc(k === 'control' ? '控制面' : k === 'conversation' ? '会话面' : k)}</div>`
        + `<div class="cap-chips">${arr.map((c) => `<span>${esc(c)}</span>`).join('') || '<span>—</span>'}</div></div>`;
    }).join('');
  }
  return '<span style="color:var(--muted)">—</span>';
}
// platforms 从 versions[] 归纳平台覆盖（W3-55：同版本 6 个包）；无 versions 就如实留空。
function platforms(vers) {
  if (!Array.isArray(vers) || !vers.length || typeof vers[0] === 'string') return null;
  const os = [], arch = [];
  vers.forEach((v) => {
    const o = v.os || '', a = v.arch || '';
    if (o && !os.includes(o)) os.push(o);
    if (a && !arch.includes(a)) arch.push(a);
  });
  if (!os.length && !arch.length) return null;
  return { os, arch, n: vers.length };
}
function fmtSize(n) {
  if (!n) return '';
  const mb = n / 1048576;
  return mb >= 1 ? mb.toFixed(1) + ' MB' : Math.round(n / 1024) + ' KB';
}
function confBadge(p) {
  const c = p.conformance || {};
  if (c.pass == null && c.fail == null) return null;
  const bad = (c.fail || 0) > 0;
  // 卡片上只给三个数（通过/告警/失败），完整口径放 title（详情弹层里有整句）
  return { cls: bad ? 'badge bad' : 'badge', text: `验证 ${c.pass || 0}/${c.warn || 0}/${c.fail || 0}`,
           title: `契约验证 通过 ${c.pass || 0} / 告警 ${c.warn || 0} / 失败 ${c.fail || 0}（模式 ${c.mode || '—'}，${c.at || '—'}）` };
}

// 卡片事实行：ID / 作者 / 能力数 / 平台覆盖 / 验证摘要 / 清单新鲜度
function factsHTML(p) {
  const f = [];
  f.push(`<span class="pl-fact"><code>${esc(p.plugin_id)}</code></span>`);
  if (p.author) f.push(`<span class="pl-fact">${esc(p.author)}</span>`);
  const nc = capCount(p.capabilities);
  if (nc) f.push(`<span class="pl-fact">能力 ${nc} 项</span>`);
  const pf = platforms(p.versions);
  if (pf) {
    const names = pf.os.map((o) => OS_LABEL[o] || o).join('/') || '未标平台';
    f.push(`<span class="pl-fact">${esc(names)}${pf.arch.length ? ' · ' + pf.arch.join('/') : ''}（${pf.n} 包）</span>`);
  }
  const cb = confBadge(p);
  if (cb) f.push(`<span class="pl-fact ${cb.cls}" title="${esc(cb.title)}">${esc(cb.text)}</span>`);
  if (p.repo) f.push(`<span class="pl-fact"><a href="https://github.com/${esc(p.repo)}" target="_blank" rel="noreferrer">${esc(p.repo)} ${svgIcon('external', 11)}</a></span>`);
  return f.join('');
}

// stateChip 右上角状态：已安装/可升级/未安装/本机装不了，一眼看出下一步该点什么。
function stateChip(p) {
  if (p.installed) {
    if (p.latest && p.version !== p.latest) return `<span class="pl-state stale">v${esc(p.version)} → v${esc(p.latest)}</span>`;
    return `<span class="pl-state ok">已安装 v${esc(p.version || '?')}</span>`;
  }
  if (p.installable === false) return '<span class="pl-state">本机无可用包</span>';
  return '<span class="pl-state">未安装</span>';
}

function cardHTML(p, withStoreActions) {
  const acts = [];
  if (withStoreActions) {
    if (p.installed) {
      if (p.latest && p.version !== p.latest) acts.push(`<button class="btn small primary" data-op="upgrade" data-pid="${esc(p.plugin_id)}">升级到 ${esc(p.latest)}</button>`);
      acts.push(`<button class="btn small danger" data-op="uninstall" data-pid="${esc(p.plugin_id)}">卸载</button>`);
    } else {
      acts.push(`<button class="btn small primary" data-op="install" data-pid="${esc(p.plugin_id)}"${p.installable === false ? ' disabled title="当前平台没有可用的注册包"' : ''}>安装${p.latest ? ' ' + esc(p.latest) : ''}</button>`);
    }
  } else if (p.installed) {
    acts.push(`<button class="btn small danger" data-op="uninstall" data-pid="${esc(p.plugin_id)}">卸载</button>`);
  }
  acts.push(`<button class="btn small" data-detail="${esc(p.plugin_id)}">详情</button>`);
  return `<div class="plugin-card">
    <div class="pl-head">
      <span class="pl-icon" style="${p.color ? 'color:' + esc(p.color) : ''}" title="${esc(pluginSlots(p).map((s) => SLOT_LABEL[s] || s).join('/'))}">${svgIcon(SLOT_ICON[pluginSlots(p)[0]] || 'cpu')}</span>
      <span class="pl-name" title="${esc(p.name)}">${esc(p.name)}</span>
      ${slotTags(p)}
      ${stateChip(p)}
    </div>
    <p class="pl-desc" title="${esc(p.description)}">${esc(p.description) || '<span style="color:var(--muted)">（无描述）</span>'}</p>
    <div class="pl-facts">${factsHTML(p)}</div>
    <div class="pl-actions">${acts.join('')}</div>
  </div>`;
}

async function switchSub(sub) {
  $$all('.subtab').forEach((b) => b.classList.toggle('active', b.dataset.sub === sub));
  $$('#subStore').classList.toggle('hidden', sub !== 'store');
  $$('#subInstalled').classList.toggle('hidden', sub !== 'installed');
  $$('#subUpdates').classList.toggle('hidden', sub !== 'updates');
  if (sub === 'store') await loadStore();
  if (sub === 'installed') await loadInstalled();
  if (sub === 'updates') await loadUpdates();
}

let storeList = [];
async function loadStore() {
  let plugins = [], errs = [];
  // 商店拉取失败（注册表不可达）不该让人以为「一个插件都没装」：错因留在商店页，
  // 同时把已安装列表顶上来，否则用户在商店页看不到任何卡片、也想不到要点另一个子页签。
  try { plugins = await api('/gw/plugins/store'); } catch (e) {
    $$('#subStore').innerHTML = `<div class="pl-empty">加载商店失败：${esc(e.message)}<br>
      <span style="color:var(--muted)">本地已安装的插件不受影响，见「已安装插件」。</span></div>`;
    switchSub('installed');
    return;
  }
  try { errs = await api('/gw/plugins/store/errors'); } catch (_) {}
  storeList = plugins;
  $$('#subStore').innerHTML = `
    <div class="pl-toolbar">
      <input class="ipt" id="storeSearch" placeholder="搜索插件…" style="width:220px;margin:0">
      <button class="btn small" data-op="refresh-catalog">重新拉清单</button>
      <span class="pl-fact">共 ${plugins.length} 个条目</span>
      ${errs.length ? `<span class="pl-errors">${svgIcon('warn', 13)} ${errs.length} 个注册条目有问题，商店已忽略它们</span>` : ''}
      ${plugins.length && plugins[0].catalog_updated_at ? `<span class="pl-fact">清单 ${esc(plugins[0].catalog_source || '')} · ${esc(plugins[0].catalog_updated_at.slice(0, 16))}</span>` : ''}
    </div>
    <div id="storeGrid">${groupsHTML(plugins, (p) => cardHTML(p, true))}</div>`;
  $$('#storeSearch').addEventListener('input', (e) => {
    const q = e.target.value.trim().toLowerCase();
    $$all('#storeGrid .plugin-card').forEach((c) => { c.style.display = c.textContent.toLowerCase().includes(q) ? '' : 'none'; });
    // 整组都不可见时把组标题也藏掉，否则只剩标题像「搜索无结果」
    $$all('#storeGrid .pl-group-title').forEach((h) => {
      const grid = h.nextElementSibling;
      const any = grid && Array.from(grid.children).some((c) => c.style.display !== 'none');
      h.style.display = any ? '' : 'none';
      if (grid) grid.style.display = any ? '' : 'none';
    });
  });
}

async function loadInstalled() {
  let plugins = [];
  try { plugins = await api('/gw/plugins'); } catch (e) { $$('#subInstalled').innerHTML = `<div class="pl-empty">加载失败：${esc(e.message)}</div>`; return; }
  if (!plugins.length) { $$('#subInstalled').innerHTML = '<div class="pl-empty">尚未安装插件</div>'; return; }
  storeList = storeList.concat(plugins.filter((p) => !storeList.some((s) => s.plugin_id === p.plugin_id)));
  $$('#subInstalled').innerHTML = `<div class="pl-toolbar"><span class="pl-fact">共 ${plugins.length} 个</span></div>` + groupsHTML(plugins, (p) => cardHTML(p, false));
}

async function loadUpdates() {
  let u;
  try { u = await api('/gw/updates'); } catch (e) { $$('#subUpdates').innerHTML = `<div class="pl-empty">加载失败：${esc(e.message)}</div>`; return; }
  const gw = u.gateway || {}, core = u.core || {}, job = u.job || {};
  $$('#subUpdates').innerHTML = `
    <div class="pl-grid" style="grid-template-columns:1fr">
      <div class="plugin-card">
        <div class="pl-head"><span class="pl-icon">${svgIcon('cpu')}</span><span class="pl-name">ww3-gateway</span><span class="pl-state">v${esc(gw.current || '?')}</span></div>
        <p class="pl-desc">对外唯一入口，不参与自动升级（协议兼容前提下整包手动替换）。</p>
        <div class="pl-facts"><span class="pl-fact">${esc(gw.note || '请整包替换 gateway 可执行文件。')}</span></div>
      </div>
      <div class="plugin-card">
        <div class="pl-head"><span class="pl-icon">${svgIcon('cpu')}</span><span class="pl-name">ww3-core</span>
          ${core.update ? `<span class="pl-state stale">v${esc(core.current || '?')} → v${esc(core.latest || '?')}</span>` : `<span class="pl-state ok">v${esc(core.current || '?')} 已最新</span>`}</div>
        <p class="pl-desc">${esc(core.changelog || '业务运行时：路由/账号/记账/插件调用。')}</p>
        <div class="pl-actions">
          ${core.update ? `<button class="btn small primary" data-step="download">下载 ${esc(core.latest)}</button>` : ''}
          ${job.state === 'ready' ? `<button class="btn small primary" data-step="apply">应用并重启 core</button>` : ''}
          ${job.state === 'downloading' ? `<span class="pl-fact">下载中 ${job.progress || 0}%</span>` : ''}
        </div>
      </div>
    </div>`;
}

// ---------- 详情弹层 ----------
function showDetail(pid) {
  const p = storeList.find((x) => x.plugin_id === pid);
  if (!p) { toast('找不到插件条目：' + pid, 'err'); return; }
  $$('#detailTitle').textContent = (p.name || p.plugin_id) + '　' + (p.version && p.installed ? 'v' + p.version : '');
  const kv = [];
  kv.push(['插件 ID', `<code>${esc(p.plugin_id)}</code>`]);
  kv.push(['插槽', esc(pluginSlots(p).map((s) => SLOT_LABEL[s] || s).join(' / ') || '—')]);
  if (p.type) kv.push(['注册类型', esc(p.type === 'main' ? '主程序包' : '插件')]);
  kv.push(['已安装', p.installed ? `v${esc(p.version || '未知')}` : '否']);
  kv.push(['最新版', esc(p.latest || '—')]);
  kv.push(['作者', esc(p.author || '—')]);
  kv.push(['仓库', p.repo ? `<a href="https://github.com/${esc(p.repo)}" target="_blank" rel="noreferrer">${esc(p.repo)}</a>` : '—']);
  kv.push(['来源', esc(p.source || '—')]);
  if (p.catalog_source) kv.push(['清单来源', `${esc(p.catalog_source)} · ${esc((p.catalog_updated_at || '').slice(0, 19))}`]);
  if (p.catalog_error) kv.push(['清单状态', `<span style="color:var(--warn)">${esc(p.catalog_error)}（显示的是上次成功的快照）</span>`]);
  const c = p.conformance || {};
  if (c.pass != null || c.fail != null) {
    kv.push(['契约验证', `${c.pass || 0} 通过 / ${c.warn || 0} 告警 / ${c.fail || 0} 失败（模式 ${esc(c.mode || '—')}，${esc(c.at || '—')}）`]);
  } else {
    kv.push(['契约验证', `<span style="color:var(--muted)">作者未提交准入摘要（可选信息，不影响安装）</span>`]);
  }
  const vers = Array.isArray(p.versions) && p.versions.length && typeof p.versions[0] === 'object' ? p.versions : [];
  $$('#detailBody').innerHTML = `
    <p class="pl-desc" style="-webkit-line-clamp:unset">${esc(p.description) || '（无描述）'}</p>
    <div class="detail-sec"><dl class="detail-kv">${kv.map(([k, v]) => `<dt>${esc(k)}</dt><dd>${v}</dd>`).join('')}</dl></div>
    <div class="detail-sec"><h4>能力</h4>${capChips(p.capabilities)}</div>
    ${vers.length ? `<div class="detail-sec"><h4>版本包（${vers.length}）</h4>
      <table class="detail-table"><thead><tr><th>版本</th><th>平台</th><th>包</th><th>大小</th><th>更新说明</th></tr></thead>
      <tbody>${vers.map((v) => `<tr><td>${esc(v.version)}</td><td>${esc((OS_LABEL[v.os] || v.os || '通用') + ' ' + (v.arch || ''))}</td>
        <td><code>${esc(v.file || '—')}</code></td><td>${esc(fmtSize(v.size))}</td><td>${esc(v.changelog || '—')}</td></tr>`).join('')}</tbody></table></div>` : ''}`;
  $$('#detailOverlay').classList.remove('hidden');
}

async function pluginAction(e) {
  const b = e.target.closest('[data-op]');
  if (!b) return;
  if (b.dataset.op === 'refresh-catalog') {
    try { const r = await api('/gw/registry/refresh', { method: 'POST' }); toast(r.message, 'ok'); loadStore(); } catch (err) { toast('失败：' + err.message, 'err'); }
    return;
  }
  const { op, pid } = b.dataset;
  if (op === 'uninstall' && !confirm(`确定卸载 ${pid}？凭据、统计与日志都保留在安装树之外。`)) return;
  try {
    const r = await api('/gw/plugins/' + op, { method: 'POST', body: JSON.stringify({ plugin_id: pid }) });
    toast(r.message || '操作成功', 'ok');
    await Promise.all([loadStore(), loadInstalled()]);
  } catch (err) { toast('失败：' + err.message, 'err'); }
}
$$all('.subtab').forEach((b) => b.addEventListener('click', () => switchSub(b.dataset.sub)));
document.addEventListener('click', (e) => {
  if (e.target.closest('[data-op]')) pluginAction(e);
  const d = e.target.closest('[data-detail]');
  if (d) showDetail(d.dataset.detail);
  const b = e.target.closest('[data-step]');
  if (b) updateStep(b.dataset.step);
});
$$('#detailClose').addEventListener('click', () => $$('#detailOverlay').classList.add('hidden'));
$$('#detailOverlay').addEventListener('click', (e) => { if (e.target.id === 'detailOverlay') $$('#detailOverlay').classList.add('hidden'); });
async function updateStep(step) {
  try {
    const r = await api('/gw/updates/' + step, { method: 'POST' });
    toast(r.message || '完成', 'ok'); loadUpdates();
  } catch (err) { toast('失败：' + err.message, 'err'); }
}
switchSub('store');
