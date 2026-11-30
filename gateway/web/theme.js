// 内容页（iframe 内）主题同步：宿主（gateway 首页）持有主题，本页只跟随。
//
// 三条通道，缺一不可：
//   1. 首屏读 localStorage['ww3.theme'] —— 同源（gateway origin），宿主写的值这里直接可读；
//   2. storage 事件 —— 其它同源文档（宿主/兄弟 iframe）改值时浏览器自动广播，无需 postMessage；
//   3. message 事件 —— 跨 origin 的插件页（/ext/<id>/* 是另一个端口，读不到宿主 localStorage），
//      由宿主 postMessage 广播 {type:'ww3-theme',mode,accent}。插件作者若要跟随主题，监听这一条即可。
// 必须在样式表之前执行，否则首屏会闪一下错误配色（与宿主 index.html 的内联预置同理）。
(function () {
  var KEY = 'ww3.theme';
  function apply(t) {
    var mode = (t && t.mode) || 'auto';
    var dark = mode === 'dark' || (mode === 'auto' && !window.matchMedia('(prefers-color-scheme: light)').matches);
    var el = document.documentElement;
    el.setAttribute('data-mode', dark ? 'dark' : 'light');
    el.setAttribute('data-accent', (t && t.accent) || 'blue');
  }
  function read() {
    try { apply(JSON.parse(localStorage.getItem(KEY) || '{}')); } catch (e) { apply({}); }
  }
  read();
  window.addEventListener('storage', read);
  window.addEventListener('message', function (ev) {
    var d = ev.data;
    if (d && d.type === 'ww3-theme') apply(d);
  });
})();
