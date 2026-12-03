// gateway 设置页（接口与安全，经 /gw/ui/settings.html 加载）
const $$ = (sel) => document.querySelector(sel);
async function api(path, opts = {}) {
  const r = await fetch(path, { headers: { 'Content-Type': 'application/json' }, credentials: 'same-origin', ...opts });
  if (r.status === 401) { parent.postMessage({ type: 'ww3-auth' }, '*'); throw new Error('需要管理口令'); }
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(data.error || path + ' 请求失败');
  return data;
}
function toast(msg, kind) { parent.postMessage({ type: 'ww3-toast', msg, kind }, '*'); }
function status(msg, error = false) {
  const el = $$('#saveStatus');
  el.textContent = msg;
  el.classList.toggle('error', error);
}

function splitListen(s) {
  const v = (s || '').trim(), i = v.lastIndexOf(':');
  if (i <= 0) return { host: '127.0.0.1', port: 7863 };
  return { host: v.slice(0, i), port: Number(v.slice(i + 1)) || 7863 };
}
let adminSet = false;
function updateListenRisk() {
  const host = $$('#setHost').value === '__custom__' ? $$('#setHostCustom').value.trim() : $$('#setHost').value;
  const loopback = ['127.0.0.1', 'localhost', '::1'].includes(host);
  $$('#listenRiskTip').hidden = loopback || adminSet || !!$$('#setAdminPass').value.trim();
}

let loaded = false;
let revision = 0;
let saving = false;
let savedBody = null;
function snapshot() {
  let host = $$('#setHost').value;
  if (host === '__custom__') host = $$('#setHostCustom').value.trim();
  if (!host) throw new Error('请填写监听主机');
  const port = Number($$('#setPort').value);
  if (!Number.isInteger(port) || port < 1 || port > 65535) throw new Error('端口必须在 1 到 65535 之间');
  const body = { listen: `${host}:${port}`, api_key: $$('#setApiKey').value, autostart: $$('#setAutostart').checked, trace: $$('#setTrace').checked, debug: $$('#setDebug').checked };
  const ap = $$('#setAdminPass').value;
  if (ap && !ap.startsWith('***')) body.admin_password = ap;
  return body;
}
async function flush() {
  if (saving || !loaded) return;
  saving = true;
  try {
    while (true) {
      const current = revision;
      lastAttemptRevision = current;
      let body;
      try { body = snapshot(); }
      catch (err) { status(err.message, true); toast(err.message, 'err'); return; }
      const serialized = JSON.stringify(body);
      if (serialized === savedBody) { status('已保存'); return; }
      status('正在保存…');
      try {
        await api('/gw/config', { method: 'PUT', body: serialized });
      } catch (err) {
        status('保存失败：' + err.message + '（修改后重试）', true);
        toast('保存失败：' + err.message, 'err');
        return;
      }
      savedBody = serialized;
      if (body.admin_password) {
        adminSet = true;
        // 只清除本次已保存的口令；请求期间用户可能输入了新值。
        if ($$('#setAdminPass').value === body.admin_password) $$('#setAdminPass').value = '';
        $$('#setAdminPass').placeholder = '已设置（留空则不修改）';
        updateListenRisk();
        // 口令字段已清空后，基线也应与当前表单一致。
        if (revision === current) savedBody = JSON.stringify(snapshot());
      }
      if (revision === current) { status('已保存（监听地址变更需重启生效）'); return; }
    }
  } finally {
    saving = false;
    // 失败时不自动重试；但请求结束前发生的修改仍需单独保存。
    if (revision !== lastAttemptRevision) queueMicrotask(flush);
  }
}
let lastAttemptRevision = 0;
function changed() {
  if (!loaded) return;
  revision++;
  flush();
}

async function load() {
  try {
    const g = await api('/gw/state');
    const li = splitListen(g.listen_config || g.listen || '127.0.0.1:7863');
    if (['127.0.0.1', '0.0.0.0'].includes(li.host)) { $$('#setHost').value = li.host; $$('#setHostCustom').value = ''; }
    else { $$('#setHost').value = '__custom__'; $$('#setHostCustom').value = li.host; }
    $$('#setHostCustomRow').hidden = $$('#setHost').value !== '__custom__';
    $$('#setPort').value = li.port;
    $$('#setApiKey').value = g.api_key || '';
    $$('#setAdminPass').value = '';
    adminSet = !!g.admin_password_set;
    $$('#setAdminPass').placeholder = adminSet ? '已设置（留空则不修改）' : '未设置（面板免登录）';
    $$('#setAutostart').checked = !!g.autostart;
    $$('#setTrace').checked = !!g.trace;
    $$('#setDebug').checked = !!g.debug;
    updateListenRisk();
    savedBody = JSON.stringify(snapshot());
    loaded = true;
  } catch (err) { status('加载失败：' + err.message, true); toast('加载失败：' + err.message, 'err'); }
}
$$('#setHost').addEventListener('change', () => {
  $$('#setHostCustomRow').hidden = $$('#setHost').value !== '__custom__';
  updateListenRisk();
  if ($$('#setHost').value !== '__custom__' || $$('#setHostCustom').value.trim()) changed();
});
$$('#setHostCustom').addEventListener('input', updateListenRisk);
$$('#setAdminPass').addEventListener('input', updateListenRisk);
for (const id of ['setHostCustom', 'setPort', 'setApiKey', 'setAdminPass']) $$('#' + id).addEventListener('blur', changed);
for (const id of ['setAutostart', 'setTrace', 'setDebug']) $$('#' + id).addEventListener('change', changed);
$$('#toggleApiKey').addEventListener('click', async () => {
  const input = $$('#setApiKey');
  const visible = input.type === 'password';
  if (visible && input.value.startsWith('***')) {
    try {
      const r = await api('/gw/secret?key=api_key');
      input.value = r.value || '';
      // 回显明文不属于用户修改，不得触发一次自动保存。
      savedBody = JSON.stringify(snapshot());
    } catch (err) { toast('显示密钥失败：' + err.message, 'err'); return; }
  }
  input.type = visible ? 'text' : 'password';
  const btn = $$('#toggleApiKey');
  btn.setAttribute('aria-pressed', String(visible));
  btn.setAttribute('aria-label', visible ? '隐藏 API-Key' : '显示 API-Key');
  btn.title = visible ? '隐藏 API-Key' : '显示 API-Key';
});
load();
