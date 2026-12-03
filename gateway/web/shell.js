// wild-work3 宿主框架（gateway 提供）：导航 + iframe 容器 + 加载态。
// 各组件（core/gateway/插件）的页面都经 iframe 嵌入，资源自包含。
const $$ = (sel) => document.querySelector(sel);
const $$all = (sel) => Array.from(document.querySelectorAll(sel));

async function api(path, opts = {}) {
  const r = await fetch(path, { headers: { 'Content-Type': 'application/json' }, credentials: 'same-origin', ...opts });
  if (r.status === 401) { showAdminLogin(); throw new Error('需要管理口令'); }
  const data = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(data.error || path + ' 请求失败');
  return data;
}
function toast(msg, kind = '') {
  const wrap = $$('#toast'); if (!wrap) return;
  const el = document.createElement('div');
  el.className = 'toast ' + kind;
  el.textContent = msg;
  wrap.appendChild(el);
  setTimeout(() => { el.style.transition = 'opacity .3s'; el.style.opacity = '0'; setTimeout(() => el.remove(), 320); }, 2600);
}
function confirmBox(title, msg) {
  return new Promise((resolve) => {
    const ov = $$('#confirmOverlay'), ok = $$('#confirmOk'), cancel = $$('#confirmCancel');
    $$('#confirmTitle').textContent = title || '确认';
    $$('#confirmBody').innerHTML = msg || '';
    cancel.classList.remove('hidden'); ok.classList.remove('hidden');
    ov.classList.remove('hidden');
    const done = (v) => { ov.classList.add('hidden'); ok.removeEventListener('click', onOk); cancel.removeEventListener('click', onCancel); resolve(v); };
    const onOk = () => done(true), onCancel = () => done(false);
    ok.addEventListener('click', onOk); cancel.addEventListener('click', onCancel);
  });
}
function esc(s) { return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c])); }

// ---------- 顶栏 ----------
async function loadTopbar() {
  const g = await api('/gw/state');
  const v = await api('/gw/version');
  $$('#ver').textContent = 'v' + v.gateway;
  $$('#serverLine').textContent = `本地服务${v.core ? ' · core v' + v.core : ''} · IPC v${v.protocol}`;
  $$('#apiAddr .val').textContent = `http://${g.listen || '127.0.0.1:7863'}/v1`;
  $$('#apiKeyDisplay .val').textContent = g.api_key || '(未设置)';
}

// ---------- 布局与导航 ----------
let layout = { main: [], settings: [] };
let activeMain = null, activeSettings = null;

// 标签溢出：标签条内横向滚动 + 两侧箭头 + 激活标签自动滚到可见。
function setupTabsScroller(navId, prevId, nextId) {
  const nav = $$('#' + navId), prev = $$('#' + prevId), next = $$('#' + nextId);
  if (!nav || !prev || !next) return null;
  function refresh() {
    const max = nav.scrollWidth - nav.clientWidth;
    const on = max > 1;
    prev.hidden = !on; next.hidden = !on;
    if (on) { prev.disabled = nav.scrollLeft <= 0; next.disabled = nav.scrollLeft >= max - 1; }
  }
  prev.addEventListener('click', () => nav.scrollBy({ left: -220, behavior: 'smooth' }));
  next.addEventListener('click', () => nav.scrollBy({ left: 220, behavior: 'smooth' }));
  nav.addEventListener('scroll', refresh);
  window.addEventListener('resize', refresh);
  return {
    refresh,
    reveal(key) {
      const btn = nav.querySelector('.mtab[data-tab="' + CSS.escape(key) + '"]');
      if (!btn) return;
      const r = nav.getBoundingClientRect(), b = btn.getBoundingClientRect();
      if (b.left < r.left) nav.scrollBy({ left: b.left - r.left - 10, behavior: 'smooth' });
      else if (b.right > r.right) nav.scrollBy({ left: b.right - r.right + 10, behavior: 'smooth' });
      refresh();
    },
  };
}
const mainScroller = setupTabsScroller('mainTabs', 'mainTabsPrev', 'mainTabsNext');
const settingsScroller = setupTabsScroller('settingsTabs', 'settingsTabsPrev', 'settingsTabsNext');

let layoutRetry = null;
async function loadLayout() {
  try {
    layout = await api('/gw/ui/layout');
    renderMainTabs();
    renderSettingsTabs();
    if (layout.ready) { clearTimeout(layoutRetry); layoutRetry = null; }
    else scheduleLayoutRetry();
  } catch (err) {
    scheduleLayoutRetry();
  }
}
function scheduleLayoutRetry() {
  if (layoutRetry === null) layoutRetry = setTimeout(() => { layoutRetry = null; loadLayout(); }, 1000);
}

function tabKey(s) { return `${s.owner}:${s.plugin || ''}:${s.slot_id}`; }
function srcOf(s) { return s.prefix + '/' + s.entry; }

function renderMainTabs() {
  const nav = $$('#mainTabs');
  nav.innerHTML = layout.main.map((s) => `<button class="mtab" data-tab="${esc(tabKey(s))}">${esc(s.title)}</button>`).join('') +
    (layout.ready ? '' : '<button class="mtab loading-tab" disabled aria-label="界面加载中">加载中…</button>');
  nav.querySelectorAll('.mtab[data-tab]').forEach((b) => b.addEventListener('click', () => switchMain(b.dataset.tab)));
  if (mainScroller) mainScroller.refresh();
  if (!findMain(activeMain)) {
    activeMain = null;
    if (layout.main.length) switchMain(tabKey(layout.main[0]));
  } else {
    nav.querySelectorAll('.mtab[data-tab]').forEach((b) => b.classList.toggle('active', b.dataset.tab === activeMain));
  }
}

function renderSettingsTabs() {
  const nav = $$('#settingsTabs');
  nav.innerHTML = layout.settings.map((s) => `<button class="mtab" data-tab="${esc(tabKey(s))}">${esc(s.title)}</button>`).join('') +
    (layout.ready ? '' : '<button class="mtab loading-tab" disabled aria-label="界面加载中">加载中…</button>');
  nav.querySelectorAll('.mtab[data-tab]').forEach((b) => b.addEventListener('click', () => switchSettings(b.dataset.tab)));
  if (settingsScroller) settingsScroller.refresh();
  if (!findSettings(activeSettings)) {
    activeSettings = null;
    if (layout.settings.length && !$$('#settingsOverlay').classList.contains('hidden')) switchSettings(tabKey(layout.settings[0]));
  } else {
    nav.querySelectorAll('.mtab[data-tab]').forEach((b) => b.classList.toggle('active', b.dataset.tab === activeSettings));
  }
}

function findMain(key) { return layout.main.find((s) => tabKey(s) === key); }
function findSettings(key) { return layout.settings.find((s) => tabKey(s) === key); }

function showLoading(show, text) {
  $$('#frameLoading').style.display = show ? '' : 'none';
  if (text) $$('#loadText').textContent = text;
}
function showFrameError(msg) {
  const e = $$('#frameError');
  if (msg) { e.hidden = false; e.innerHTML = msg; } else { e.hidden = true; }
}

// 切主面板：先 ensure（插件才需要），再设 iframe src。
async function switchMain(key) {
  const s = findMain(key); if (!s) return;
  activeMain = key;
  $$all('#mainTabs .mtab').forEach((b) => b.classList.toggle('active', b.dataset.tab === key));
  if (mainScroller) mainScroller.reveal(key);
  showFrameError('');
  if (s.owner === 'ext') {
    showLoading(true, '正在启动插件界面…');
    try {
      await api('/gw/ui/ensure', { method: 'POST', body: JSON.stringify({ plugin_id: s.plugin }) });
      showLoading(false);
    } catch (err) {
      showLoading(false); showFrameError(`插件界面启动失败：${esc(err.message)}`);
      return;
    }
  } else {
    showLoading(false);
  }
  $$('#frame').src = srcOf(s);
}

// 设置面板同理。
async function switchSettings(key) {
  const s = findSettings(key); if (!s) return;
  activeSettings = key;
  $$all('#settingsTabs .mtab').forEach((b) => b.classList.toggle('active', b.dataset.tab === key));
  if (settingsScroller) settingsScroller.reveal(key);
  $$('#setFrameError').hidden = true;
  if (s.owner === 'ext') {
    $$('#setLoading').style.display = '';
    try {
      await api('/gw/ui/ensure', { method: 'POST', body: JSON.stringify({ plugin_id: s.plugin }) });
      $$('#setLoading').style.display = 'none';
    } catch (err) {
      $$('#setLoading').style.display = 'none';
      $$('#setFrameError').hidden = false;
      $$('#setFrameError').innerHTML = `插件界面启动失败：${esc(err.message)}`;
      return;
    }
  } else {
    $$('#setLoading').style.display = 'none';
  }
  $$('#setFrame').src = srcOf(s);
}

// ---------- 设置 overlay ----------
$$('#btnSettings').addEventListener('click', async () => {
  $$('#settingsOverlay').classList.remove('hidden');
  if (layout.settings.length && !activeSettings) switchSettings(tabKey(layout.settings[0]));
});
$$('#setClose').addEventListener('click', () => $$('#settingsOverlay').classList.add('hidden'));

// ---------- 外观主题（宿主是唯一持有者） ----------
// 宿主写 localStorage['ww3.theme'] 后：同源 iframe（core 页与 gateway 内容页）靠 storage 事件自动跟随，
// 跳 origin 的插件页（/ext/<id>/* 在另一个端口）只能靠 postMessage，两条广播都发。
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
  } catch (_) { /* 本地配置损坏就回退默认 */ }
}
function themeIsDark() {
  return THEME.mode === 'dark' || (THEME.mode === 'auto' && !window.matchMedia('(prefers-color-scheme: light)').matches);
}
function applyTheme() {
  const el = document.documentElement;
  el.setAttribute('data-mode', themeIsDark() ? 'dark' : 'light');
  el.setAttribute('data-accent', THEME.accent);
}
function broadcastTheme() {
  const msg = { type: 'ww3-theme', mode: THEME.mode, accent: THEME.accent };
  $$all('iframe').forEach((f) => { try { f.contentWindow.postMessage(msg, '*'); } catch (_) { /* 未加载完就跳过，子页首屏自己读 localStorage */ } });
}
function setTheme(patch) {
  Object.assign(THEME, patch);
  applyTheme();
  try { localStorage.setItem(THEME_KEY, JSON.stringify({ mode: THEME.mode, accent: THEME.accent })); } catch (_) {}
  renderThemeOverlay();
  broadcastTheme();
}
function renderThemeOverlay() {
  $$all('#themeMode .seg-btn').forEach((b) => b.classList.toggle('active', b.dataset.mode === THEME.mode));
  $$('#themeAccents').innerHTML = THEME.accents.map((a) => `
    <div class="theme-swatch ${a.id === THEME.accent ? 'active' : ''}" data-accent="${a.id}" title="${esc(a.name)}">
      <span class="dot" style="background:${a.color}"></span><span>${esc(a.name)}</span>
    </div>`).join('');
}
$$('#btnTheme').addEventListener('click', () => { renderThemeOverlay(); $$('#themeOverlay').classList.remove('hidden'); });
$$('#themeClose').addEventListener('click', () => $$('#themeOverlay').classList.add('hidden'));
$$('#themeMode').addEventListener('click', (e) => { const b = e.target.closest('.seg-btn'); if (b) setTheme({ mode: b.dataset.mode }); });
$$('#themeAccents').addEventListener('click', (e) => { const s = e.target.closest('.theme-swatch'); if (s) setTheme({ accent: s.dataset.accent }); });
// auto 模式下跟随系统深浅色变化（宿主与子页各自监听，值同一份 localStorage）
window.matchMedia('(prefers-color-scheme: light)').addEventListener('change', () => { if (THEME.mode === 'auto') { applyTheme(); broadcastTheme(); } });

// ---------- 帮助 ----------
const HELP_HTML = `
  <div class="help-content">
    <h4>基本用法</h4>
    <ol>
      <li>在「插件管理」安装渠道插件；账号管理页会自动出现该插件声明的渠道按钮。</li>
      <li>把客户端的 <b>Base URL</b> 设为顶部显示的 OpenAI 接口地址，<b>API Key</b> 用顶部显示的值。</li>
      <li>可在「设置」中修改监听地址、API-Key、管理口令与开机自启。</li>
    </ol>
    <h4 class="risk">风险声明</h4>
    <ul>
      <li>本工具默认仅在本机 <code>127.0.0.1</code> 提供聚合服务；账户凭据保存在各插件私有目录，请勿泄露。</li>
      <li>各渠道账号由用户自行获取，使用须遵守对应服务条款。</li>
      <li>请勿对上游服务做批量/穷举探测，避免触发风控。</li>
    </ul>
  </div>`;
$$('#btnHelp').addEventListener('click', () => { $$('#helpBody').innerHTML = HELP_HTML; $$('#helpOverlay').classList.remove('hidden'); });
$$('#helpClose').addEventListener('click', () => $$('#helpOverlay').classList.add('hidden'));

// ---------- 管理登录 ----------
function showAdminLogin() {
  const ov = $$('#adminLoginOverlay');
  if (ov.classList.contains('hidden')) { $$('#adminErr').classList.add('hidden'); $$('#adminPass').value = ''; ov.classList.remove('hidden'); setTimeout(() => $$('#adminPass').focus(), 60); }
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

// ---------- 内容页（iframe）→ 宿主的消息 ----------
// gateway 自己的内容页（/gw/ui/*）没有 toast 容器与登录弹层，靠 postMessage 交给宿主。
// 缺这个监听时，“保存成功/安装失败”会静默消失（看起来像后端没反应）。
window.addEventListener('message', (ev) => {
  const d = ev.data || {};
  if (d.type === 'ww3-toast') toast(String(d.msg || ''), d.kind === 'err' ? 'err' : d.kind === 'ok' ? 'ok' : '');
  else if (d.type === 'ww3-auth') showAdminLogin();
  else if (d.type === 'ww3-theme-req') { renderThemeOverlay(); broadcastTheme(); } // 子页首屏主动要主题（跳 origin 插件页用）
});

// ---------- 启动 ----------
async function startApp() {
  await loadTopbar();
  await loadLayout();
}
(async function init() {
  loadThemePref();
  applyTheme();
  try {
    const s = await api('/gw/session');
    if (s.required && !s.authenticated) { showAdminLogin(); return; }
  } catch (e) {
    toast('后端接口不可达（' + e.message + '）', 'err');
  }
  await startApp();
})();
