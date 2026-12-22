// agent-hook（插件工具管理）面板：按插件分组的工具树 + 调用台账。
//
// 页面在 gateway 的 iframe 里（/ext/agent/ui/index.html），所以对宿主的请求一律用
// **根绝对路径** /core/... —— 那些请求由浏览器发往 host origin（gateway），不是插件进程发出，
// 不受「资源必须相对路径」那条约束（那条只管 <script>/<link>/<img> 这类文档内资源）。
//
// 主题：内容页是独立文档，CSS 变量不共享；模式与强调色都由宿主持有，
// 这里通过 storage 事件（同源自动广播）+ message 广播（宿主切主题时）两条通道跟随。

const $ = (s) => document.querySelector(s);
const $$all = (s) => Array.from(document.querySelectorAll(s));

async function api(path, opts = {}) {
  const r = await fetch(path, {
    headers: { 'Content-Type': 'application/json' },
    credentials: 'same-origin',
    ...opts,
  });
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(data.error || path + ' 请求失败');
  return data;
}

function esc(s) {
  return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}
function ms(v) { return v > 0 ? v + ' ms' : '—'; }
function tsShort(t) { return t ? String(t).slice(5, 19).replace('T', ' ') : '—'; }

// ---- 主题跟随：模式 + 强调色都要跟（否则切 accent 时本页不跟着变，看着就是「和其它页不一致」）----
function applyTheme(t) {
  const el = document.documentElement;
  const mode = (t && t.mode) || 'auto';
  const dark = mode === 'dark' || (mode === 'auto' && !window.matchMedia('(prefers-color-scheme: light)').matches);
  el.setAttribute('data-mode', dark ? 'dark' : 'light');
  el.setAttribute('data-accent', (t && t.accent) || 'blue');
}
function themeFromStore() {
  try { applyTheme(JSON.parse(localStorage.getItem('ww3.theme') || '{}')); } catch (_) { /* 读不到就保持当前 */ }
}
window.addEventListener('storage', (e) => { if (!e.key || e.key === 'ww3.theme') themeFromStore(); });
window.addEventListener('message', (e) => {
  const d = e.data || {};
  if (d.type === 'ww3-theme') applyTheme(d);
});
// auto 模式下跟随系统深浅色变化（宿主切了系统主题但没动 localStorage 时这条必要）
if (window.matchMedia) {
  const mq = window.matchMedia('(prefers-color-scheme: light)');
  if (mq.addEventListener) mq.addEventListener('change', themeFromStore);
}
// 主动向好要一次主题：跳 origin 的插件页读不到宿主 localStorage，只靠 storage 事件会漏
try {
  if (window.parent && window.parent !== window) window.parent.postMessage({ type: 'ww3-theme-req' }, '*');
} catch (_) {}

const CARET = '<svg class="node-caret" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M6 3l5 5-5 5"/></svg>';

// ---- 工具树 ----
// 一级节点 = 插件（对应 GET /tools/<plugin_id>），展开后是该插件声明的全部工具。
// 展开状态记在 openSet 里，刷新后保持（用户点了哪个插件不该被一次刷新重置）。
let allTools = [];
const openSet = new Set(JSON.parse(sessionStorage.getItem('ww3.tools.open') || '[]') || []);
function saveOpen() { try { sessionStorage.setItem('ww3.tools.open', JSON.stringify([...openSet])); } catch (_) {} }

function groupByPlugin(list) {
  const m = new Map();
  for (const t of list) {
    if (!m.has(t.plugin_id)) m.set(t.plugin_id, []);
    m.get(t.plugin_id).push(t);
  }
  // 插件按 ID 字典序（core 已排好，这里再兜一次，避免依赖上游顺序）
  return [...m.entries()].sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0));
}

function toolHtml(t) {
  const key = `${t.plugin_id}/${t.tool_id}`;
  const req = t.enable_policy === 'required';
  const tags = [
    req ? '<span class="tag req">required · 不可关</span>' : '',
    t.account_required ? '<span class="tag">需账号</span>' : '',
  ].join('');
  return `<div class="tool" data-tool="${esc(key)}" data-lock="${req ? 1 : 0}">
    <div class="t-main">
      <div class="t-id">${esc(t.tool_id)} ${tags}</div>
      <div class="t-desc">${esc(t.description) || '（无描述）'}</div>
      <div class="t-meta">命令 tool --command ${esc(t.tool_id)} · 超时 ${t.timeout_seconds || 30}s${(t.file_inputs && t.file_inputs.length) ? ' · 文件输入：' + esc(t.file_inputs.join(', ')) : ''}${(t.file_outputs && t.file_outputs.length) ? ' · 文件输出：' + esc(t.file_outputs.join(', ')) : ''}</div>
      <div class="t-detail"><div class="dt-body"></div></div>
    </div>
    <div class="t-acts">
      <button class="btn small" data-act="toggle-detail">详情</button>
      <label class="sw" title="${req ? 'required 工具不可关闭' : '开启/关闭'}">
        <input type="checkbox" data-key="${esc(key)}" ${t.enabled ? 'checked' : ''} ${req ? 'disabled' : ''}>
        <span class="knob"></span>
      </label>
    </div>
  </div>`;
}

function renderTree() {
  const box = $('#tree');
  if (!allTools.length) {
    box.innerHTML = `<div class="empty">没有任何插件声明工具。<br>
      工具是插件的可选能力（<code>manifest.tools[]</code>），声明后在这里开关。</div>`;
    return;
  }
  const groups = groupByPlugin(allTools);
  box.innerHTML = groups.map(([pid, list]) => {
    const on = list.filter((t) => t.enabled).length;
    const open = openSet.has(pid);
    return `<div class="node ${open ? 'open' : ''}" data-plugin="${esc(pid)}">
      <div class="node-hd" data-act="fold">
        ${CARET}
        <span class="node-name">${esc(pid)}</span>
        <span class="node-path">/tools/${esc(pid)}</span>
        <span class="node-count">${on}/${list.length} 已启用</span>
      </div>
      <div class="node-body">${list.map(toolHtml).join('')}</div>
    </div>`;
  }).join('');
  bindTree();
}

function bindTree() {
  const box = $('#tree');
  // 折叠/展开（点标题行任意处，但别把里面的按钮当折叠）
  box.querySelectorAll('.node-hd').forEach((hd) => {
    hd.addEventListener('click', () => {
      const node = hd.closest('.node');
      const pid = node.dataset.plugin;
      node.classList.toggle('open');
      if (node.classList.contains('open')) openSet.add(pid); else openSet.delete(pid);
      saveOpen();
    });
  });
  // 开关
  box.querySelectorAll('input[data-key]').forEach((el) => {
    el.addEventListener('change', async () => {
      const [plugin_id, tool_id] = el.dataset.key.split('/');
      el.disabled = true;
      try {
        await api('api/tools/config', {
          method: 'POST',
          body: JSON.stringify({ plugin_id, tool_id, enabled: el.checked }),
        });
        toast(`${el.dataset.key} 已${el.checked ? '开启' : '关闭'}`, 'ok');
        // 就地更新计数与 tag，不整页重渲染（重渲染会丢掉刚展开的详情）
        const t = allTools.find((x) => x.plugin_id === plugin_id && x.tool_id === tool_id);
        if (t) t.enabled = el.checked;
        updateCount(plugin_id);
      } catch (e) {
        el.checked = !el.checked; // 回滚 UI，避免「看着开了其实没开」
        toast('失败：' + e.message, 'err');
      } finally {
        // required 工具永远不可关（toolHtml 已给 disabled，这里只负责事后恢复）
        el.disabled = el.closest('.tool')?.dataset.lock === '1';
      }
    });
  });
  // 工具详情（原地展开，不发网络：/api/tools 已带回 params Schema）
  box.querySelectorAll('.tool').forEach((row) => {
    const btn = row.querySelector('[data-act="toggle-detail"]');
    if (!btn) return;
    btn.addEventListener('click', (ev) => {
      ev.stopPropagation(); // 别冒泡到节点标题行（这里不在标题行，但保险）
      row.classList.toggle('open');
      btn.textContent = row.classList.contains('open') ? '收起' : '详情';
      if (row.classList.contains('open')) fillDetail(row);
    });
  });
}

// updateCount 只改该插件节点的计数，避免整树重渲染。
function updateCount(pid) {
  const node = $(`#tree .node[data-plugin="${CSS.escape(pid)}"]`);
  if (!node) return;
  const list = allTools.filter((t) => t.plugin_id === pid);
  node.querySelector('.node-count').textContent = `${list.filter((t) => t.enabled).length}/${list.length} 已启用`;
  updateStat();
}
function updateStat() {
  $('#stat').textContent = `${allTools.filter((t) => t.enabled).length}/${allTools.length} 个工具已启用`;
}

// fillDetail 渲染参数表与调用示例（W3-96：params 为紧凑参数表；examples 由 agent-hook 按
// 文件参数自动生成，含 multipart few-shot）。
function fillDetail(row) {
  const body = row.querySelector('.dt-body');
  if (body.dataset.filled === '1') return;
  const [pid, tid] = (row.dataset.tool || '').split('/');
  const t = allTools.find((x) => x.plugin_id === pid && x.tool_id === tid);
  if (!t) return;
  const path = `/tools/${pid}/${tid}`;
  const params = t.params && typeof t.params === 'object' ? t.params : {};
  const names = Object.keys(params).sort();
  const paramLines = names.length
    ? names.map((n) => {
        const p = params[n] || {};
        const tags = [p.type || '?', p.required ? '必填' : '可选'];
        if (p.default !== undefined) tags.push('默认 ' + JSON.stringify(p.default));
        if (Array.isArray(p.enum) && p.enum.length) tags.push('取值 ' + p.enum.join('|'));
        return `  --${n}  (${tags.join(', ')})${p.description ? '  ' + p.description : ''}`;
      }).join('\n')
    : '  （本工具无参数）';
  const inv = t.invoke || {};
  const exs = Array.isArray(inv.examples) ? inv.examples : [];
  const examplesHtml = exs.map((e) => `
    <div class="dt-lbl">调用示例（${esc(e.kind)}）</div>
    <pre>${esc(e.curl || '')}</pre>
    ${e.note ? `<div class="dt-note">${esc(e.note)}</div>` : ''}`).join('');
  const cliLine = inv.cli ? `\n  ${inv.cli}` : '';
  const outFiles = inv.output_files
    ? `<div class="dt-lbl">输出文件</div><pre>${esc(inv.output_files)}</pre>` : '';
  body.innerHTML = `
    <div class="dt-lbl">HTTP 端点</div>
    <pre>POST ${esc(path)}${esc(inv.content_type ? '  (' + inv.content_type + ')' : '')}</pre>
    <div class="dt-lbl">CLI 调用</div>
    <pre>&lt;plugin&gt; tool --command ${esc(tid)}${esc(cliLine.replace(/^\s*<plugin> tool|^\s*/, ' ').trim() ? '' : ' -- ...')}</pre>${examplesHtml}
    <div class="dt-lbl">参数表</div>
    <pre>${esc(paramLines)}</pre>${outFiles}`;
  body.dataset.filled = '1';
}

// ---- 调用台账 ----
async function loadLog() {
  const d = await api('api/tools/log?days=7&limit=50');
  $('#kpis').innerHTML = [
    ['总调用', d.total || 0],
    ['成功', d.ok || 0],
    ['失败', d.failed || 0],
    ['平均耗时', ms(d.avg_ms)],
  ].map(([k, v]) => `<div class="kpi"><div class="k">${k}</div><div class="v">${esc(v)}</div></div>`).join('');

  const byTool = d.by_tool || [];
  $('#byTool').innerHTML = byTool.length
    ? `<div class="tbl-scroll"><table><thead><tr><th>工具</th><th>调用</th><th>成功</th><th>失败</th><th>平均</th><th>最近</th></tr></thead><tbody>
       ${byTool.map((x) => `<tr>
         <td class="mono">${esc(x.plugin_id)}/${esc(x.tool_id)}</td>
         <td class="num">${x.total}</td>
         <td class="num good">${x.ok}</td>
         <td class="num ${x.failed ? 'bad' : ''}">${x.failed}</td>
         <td class="num">${ms(x.avg_ms)}</td>
         <td class="num">${esc(tsShort(x.last_ts))}</td></tr>`).join('')}
       </tbody></table></div>`
    : '<div class="empty">最近 7 天还没有调用记录。</div>';

  const rec = d.recent || [];
  $('#recent').innerHTML = rec.length
    ? `<div class="tbl-scroll"><table><thead><tr><th>时间</th><th>工具</th><th>结果</th><th>耗时</th><th>大小</th></tr></thead><tbody>
       ${rec.map((r) => `<tr>
         <td class="num">${esc(tsShort(r.ts))}</td>
         <td class="mono">${esc(r.plugin_id)}/${esc(r.tool_id)}</td>
         <td class="${r.ok ? 'good' : 'bad'}">${r.ok ? 'ok' : esc(r.err_kind || 'error')}</td>
         <td class="num">${ms(r.time_ms)}</td>
         <td class="num">${r.result_len ? (r.result_len + ' B') : '—'}</td></tr>`).join('')}
       </tbody></table></div>`
    : '<div class="empty">暂无记录。</div>';
}

// ---- toast（宿主有 toast 就用宿主的，独立打开时自己造一个）----
function toast(msg, kind) {
  if (window.parent && window.parent !== window) {
    window.parent.postMessage({ type: 'ww3-toast', msg, kind }, '*');
    return;
  }
  const el = document.createElement('div');
  el.textContent = msg;
  el.style.cssText = 'position:fixed;right:16px;bottom:16px;padding:8px 14px;border-radius:6px;' +
    'background:' + (kind === 'err' ? 'var(--danger)' : 'var(--ok)') + ';color:#fff;font-size:13px;z-index:99';
  document.body.appendChild(el);
  setTimeout(() => el.remove(), 2400);
}

async function refresh() {
  $('#stat').textContent = '加载中…';
  try {
    await Promise.all([loadTools(), loadLog()]);
    updateStat();
  } catch (e) {
    $('#stat').textContent = '加载失败：' + e.message;
  }
}

async function loadTools() {
  const list = await api('api/tools');
  allTools = Array.isArray(list) ? list : [];
  renderTree();
}

$('#btnRefresh').addEventListener('click', refresh);
refresh();
