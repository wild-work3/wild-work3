// loopguard-hook 仪表盘：工具开关 + 调用台账。
//
// 页面在 gateway 的 iframe 里（/ext/loopguard/ui/index.html），所以对宿主的请求一律用
// **根绝对路径** /core/... —— 那些请求由浏览器发往 host origin（gateway），不是插件进程发出，
// 不受「资源必须相对路径」那条约束（那条只管 <script>/<link>/<img> 这类文档内资源）。
//
// 主题：内容页是独立文档，CSS 变量不共享，因此要自己接宿主的 data-mode 广播。

const $ = (s) => document.querySelector(s);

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

// ---- 主题：首屏读 localStorage（同源可读），并接宿主的 postMessage 广播 ----
function applyTheme(mode) {
  if (mode === 'light' || mode === 'dark') document.documentElement.setAttribute('data-mode', mode);
  else {
    const dark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
    document.documentElement.setAttribute('data-mode', dark ? 'dark' : 'light');
  }
}
try {
  const raw = localStorage.getItem('ww3.theme');
  if (raw) applyTheme((JSON.parse(raw) || {}).mode);
} catch (_) { /* 存储被禁也能用，只是不跟自动主题 */ }
window.addEventListener('message', (e) => {
  const d = e.data || {};
  if (d.type === 'ww3-theme') applyTheme(d.mode);
});
window.addEventListener('storage', (e) => {
  if (e.key !== 'ww3.theme') return;
  try { applyTheme((JSON.parse(e.newValue) || {}).mode); } catch (_) {}
});

// ---- 工具开关 ----
let allTools = [];

async function loadTools() {
  const list = await api('/core/tools');
  allTools = Array.isArray(list) ? list : [];
  const box = $('#toolList');
  if (!allTools.length) {
    box.innerHTML = `<div class="empty">没有任何插件声明工具。<br>
      工具是插件的可选能力（<code>manifest.tools[]</code>），声明后在这里开关。</div>`;
    return;
  }
  box.innerHTML = allTools.map((t) => {
    const key = `${t.plugin_id}/${t.tool_id}`;
    return `<div class="tool">
      <div class="t-main">
        <div class="t-id">${esc(key)}</div>
        <div class="t-desc">${esc(t.description) || '（无描述）'}</div>
        <div class="t-meta">方法 ${esc(t.method || '—')} · 输出 ${esc(t.output || 'json')} · 超时 ${t.timeout_seconds || 30}s</div>
      </div>
      <label class="sw" title="开启/关闭">
        <input type="checkbox" data-key="${esc(key)}" ${t.enabled ? 'checked' : ''}>
        <span class="knob"></span>
      </label>
    </div>`;
  }).join('');

  box.querySelectorAll('input[data-key]').forEach((el) => {
    el.addEventListener('change', async () => {
      const [plugin_id, tool_id] = el.dataset.key.split('/');
      el.disabled = true;
      try {
        await api('/core/tools/config', {
          method: 'POST',
          body: JSON.stringify({ plugin_id, tool_id, enabled: el.checked }),
        });
        toast(`${el.dataset.key} 已${el.checked ? '开启' : '关闭'}`, 'ok');
      } catch (e) {
        el.checked = !el.checked; // 回滚 UI，避免「看着开了其实没开」
        toast('失败：' + e.message, 'err');
      } finally {
        el.disabled = false;
      }
    });
  });
}

// ---- 调用台账 ----
async function loadLog() {
  const d = await api('/core/tools/log?days=7&limit=50');
  $('#kpis').innerHTML = [
    ['总调用', d.total || 0],
    ['成功', d.ok || 0],
    ['失败', d.failed || 0],
    ['平均耗时', ms(d.avg_ms)],
  ].map(([k, v]) => `<div class="kpi"><div class="k">${k}</div><div class="v">${esc(v)}</div></div>`).join('');

  const byTool = d.by_tool || [];
  $('#byTool').innerHTML = byTool.length
    ? `<table><thead><tr><th>工具</th><th>调用</th><th>成功</th><th>失败</th><th>平均</th><th>最近</th></tr></thead><tbody>
       ${byTool.map((x) => `<tr>
         <td class="mono">${esc(x.plugin_id)}/${esc(x.tool_id)}</td>
         <td class="num">${x.total}</td>
         <td class="num good">${x.ok}</td>
         <td class="num ${x.failed ? 'bad' : ''}">${x.failed}</td>
         <td class="num">${ms(x.avg_ms)}</td>
         <td class="num">${esc(tsShort(x.last_ts))}</td></tr>`).join('')}
       </tbody></table>`
    : '<div class="empty">最近 7 天还没有调用记录。</div>';

  const rec = d.recent || [];
  $('#recent').innerHTML = rec.length
    ? `<table><thead><tr><th>时间</th><th>工具</th><th>结果</th><th>耗时</th><th>大小</th></tr></thead><tbody>
       ${rec.map((r) => `<tr>
         <td class="num">${esc(tsShort(r.ts))}</td>
         <td class="mono">${esc(r.plugin_id)}/${esc(r.tool_id)}</td>
         <td class="${r.ok ? 'good' : 'bad'}">${r.ok ? 'ok' : esc(r.err_kind || 'error')}</td>
         <td class="num">${ms(r.time_ms)}</td>
         <td class="num">${r.result_len ? (r.result_len + ' B') : '—'}</td></tr>`).join('')}
       </tbody></table>`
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
    'background:' + (kind === 'err' ? 'var(--err)' : 'var(--ok)') + ';color:#fff;font-size:13px;z-index:99';
  document.body.appendChild(el);
  setTimeout(() => el.remove(), 2400);
}

async function refresh() {
  $('#stat').textContent = '加载中…';
  try {
    await Promise.all([loadTools(), loadLog()]);
    $('#stat').textContent = `${allTools.filter((t) => t.enabled).length}/${allTools.length} 个工具已启用`;
  } catch (e) {
    $('#stat').textContent = '加载失败：' + e.message;
  }
}

$('#btnRefresh').addEventListener('click', refresh);
refresh();
