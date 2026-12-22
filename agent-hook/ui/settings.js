// 设置页只读写 core 已有配置端点；规则覆盖不从 effective 整份回写。
const $ = (s) => document.querySelector(s);
async function api(path, opts = {}) {
  const r = await fetch(path, { credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, ...opts });
  const d = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(d.error || `${path} 请求失败`);
  return d;
}
function status(s) { $('#status').textContent = s; }
function theme(t) {
  const mode = (t && t.mode) || 'auto';
  document.documentElement.dataset.mode = mode === 'dark' || (mode === 'auto' && !matchMedia('(prefers-color-scheme: light)').matches) ? 'dark' : 'light';
  document.documentElement.dataset.accent = (t && t.accent) || 'blue';
}
function storedTheme() { try { theme(JSON.parse(localStorage.getItem('ww3.theme') || '{}')); } catch (_) {} }
window.addEventListener('storage', e => { if (!e.key || e.key === 'ww3.theme') storedTheme(); });
window.addEventListener('message', e => { if (e.data && e.data.type === 'ww3-theme') theme(e.data); });
matchMedia('(prefers-color-scheme: light)').addEventListener?.('change', storedTheme);
if (window.parent !== window) window.parent.postMessage({ type: 'ww3-theme-req' }, '*');

function canon(v) {
  if (Array.isArray(v)) return v.map(canon);
  if (v && typeof v === 'object') return Object.fromEntries(Object.keys(v).sort().map(k => [k, canon(v[k])]));
  return v;
}
function canonRule(r) {
  return JSON.stringify(canon({ kind: r.kind || '', jsonpath: r.jsonpath || '', regex: r.regex || '',
    replacement: r.replacement || '', anchor: r.anchor || '', order: r.order || 0,
    scope: { channels: (r.scope || {}).channels || [], roles: (r.scope || {}).roles || [] } }));
}
let savedRules = '';
async function refresh() {
  status('加载中…');
  $('#loopGuard').disabled = $('#rules').disabled = $('#save').disabled = true;
  try {
    const [cfg, data] = await Promise.all([api('/core/config'), api('/core/config/rules')]);
    $('#loopGuard').checked = !!cfg.loop_guard;
    const eff = data.effective?.rules || {}, defs = data.defaults?.rules || {};
    const over = {};
    for (const [id, rule] of Object.entries(eff)) if (!defs[id] || canonRule(defs[id]) !== canonRule(rule)) over[id] = rule;
    for (const id of Object.keys(defs)) if (!eff[id]) over[id] = {};
    savedRules = Object.keys(over).length ? JSON.stringify({ rules: over }, null, 2) : '';
    $('#rules').value = savedRules;
    $('#summary').textContent = `生效 ${Object.keys(eff).length} 条 / 默认 ${Object.keys(defs).length} 条 / 覆盖 ${Object.keys(over).length} 项`;
    $('#loopGuard').disabled = $('#rules').disabled = $('#save').disabled = false;
    status('已加载');
  } catch (e) { status('读取失败：' + e.message); }
}
$('#loopGuard').addEventListener('change', async e => {
  const el = e.target, value = el.checked;
  el.disabled = true;
  try {
    await api('/core/config', { method: 'PUT', body: JSON.stringify({ loop_guard: value }) });
    status(value ? '防癫已启用' : '防癫已关闭');
  } catch (err) { el.checked = !value; status('保存失败：' + err.message); }
  finally { el.disabled = false; }
});
$('#save').addEventListener('click', async () => {
  const text = $('#rules').value.trim();
  let parsed;
  try { parsed = text ? JSON.parse(text) : null; if (parsed !== null && (!parsed || typeof parsed !== 'object' || Array.isArray(parsed))) throw Error('需要 JSON 对象'); }
  catch (err) { status('规则段不是合法 JSON：' + err.message); return; }
  $('#save').disabled = true;
  try {
    await api('/core/config/rules', { method: 'PUT', body: JSON.stringify(parsed) });
    savedRules = text; // PUT 成功即已落盘；重载失败时再次点击仍会重试
    await api('/gw/rules/reload', { method: 'POST' });
    status('规则已保存并重载');
  } catch (err) { status('规则保存/重载失败：' + err.message); }
  finally { $('#save').disabled = false; }
});
async function refreshStorage() {
  const el = $('#storageInfo');
  try {
    const d = await api('api/tools/storage');
    el.textContent = `目录：${d.path} ｜ 文件 ${d.files} 个 ｜ 占用 ${(d.bytes/1024/1024).toFixed(2)} MB ｜ 超过1天 ${d.old_files} 个 / ${(d.old_bytes/1024/1024).toFixed(2)} MB`;
  } catch (e) { el.textContent = '读取失败：' + e.message; }
}
$('#storageRefresh').addEventListener('click', refreshStorage);
$('#storageClean').addEventListener('click', async () => {
  if (!confirm('确认清理超过 1 天的工具文件？')) return;
  try {
    const d = await api('api/tools/storage/clean', { method: 'POST' });
    status(`已清理 ${d.removed} 个文件，释放 ${(d.bytes/1024/1024).toFixed(2)} MB`);
    refreshStorage();
  } catch (e) { status('清理失败：' + e.message); }
});
$('#refresh').addEventListener('click', refresh);
refresh();
refreshStorage();
