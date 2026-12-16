const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const src = fs.readFileSync(path.join(__dirname, 'app.js'), 'utf8');
const section = (a, b) => src.slice(src.indexOf(a), src.indexOf(b, src.indexOf(a)));

function harness() {
  const nodes = new Map(), calls = [];
  const node = (id) => {
    if (!nodes.has(id)) nodes.set(id, {
      innerHTML: '', hidden: false, disabled: false, dataset: {}, classList: { add() {}, remove() {} },
      addEventListener(type, fn) { this[type] = fn; },
    });
    return nodes.get(id);
  };
  const context = vm.createContext({
    $$: node, $$all: () => [], state: { providerIds: [], channelNames: {} }, CH_COLORS: { custom: '#000' },
    chOrder: () => 0, chColor: () => '#000', esc: (s) => String(s).replace(/</g, '&lt;'),
    safe: (p) => p, toast() {}, setInterval() {}, clearInterval() {},
    api: async (url, opts) => {
      calls.push([url, opts]);
      if (url === '/core/channels') return [
        { channel_id: 'old', plugin_id: 'old', enabled: true, capabilities: ['auth.begin'] },
        { channel_id: 'wb-cn', plugin_id: 'wb', enabled: true, capabilities: ['auth.begin'] },
        { channel_id: 'wb-global', plugin_id: 'wb', enabled: true, capabilities: ['auth.begin'] },
        { channel_id: 'anon', plugin_id: 'anon', enabled: true, anonymous: true, capabilities: ['auth.begin'] },
      ];
      if (url === '/core/plugins') return [
        { plugin_id: 'old', installed: true },
        { plugin_id: 'wb', installed: true, capabilities: ['auth.begin'] },
        { plugin_id: 'anon', installed: true, capabilities: ['auth.begin'] },
        { plugin_id: 'hook', name: '<Hook>', installed: true, capabilities: ['auth.begin'] },
        { plugin_id: 'missing', installed: false, capabilities: ['auth.begin'] },
      ];
      if (url === '/core/plugin-auths') return [{ plugin_id: 'hook', nickname: '<secret>' }];
      if (url.startsWith('/core/auth/methods')) return { methods: [{ id: 'form', type: 'form' }] };
      if (url === '/core/auth/begin') return { flow_id: 'f', fields: {} };
      throw Error(url);
    },
  });
  vm.runInContext(section('let channelButtons =', '// ---------- Provider 列表'), context);
  vm.runInContext(section('async function loadPluginAuths()', "$$('#acctList').addEventListener('click', async"), context);
  vm.runInContext(section('const loginOv =', '// renderLoginMethods'), context);
  vm.runInContext(section('function loginBegin()', 'function renderLoginFlow'), context);
  vm.runInContext('function renderLoginMethods() {} function renderLoginFlow() {} function schedulePoll() {} function loginStatus() {}', context);
  return { context, node, calls };
}

test('one button per channel instance: multi-channel plugin gets N buttons, anonymous gets none', async () => {
  const { context, node } = harness();
  await vm.runInContext('loadChannelButtons()', context);
  const html = node('#accountAddButtons').innerHTML;
  // 同一插件的两个渠道实例 = 两个按钮（旧版布局），不是「每种登录方式一个」也不是「每插件一个」
  assert.match(html, /data-add-channel="wb-cn"/);
  assert.match(html, /data-add-channel="wb-global"/);
  // 有渠道实例的插件**不**另开插件级凭据按钮（那正是按钮爆炸的来源）
  assert.doesNotMatch(html, /data-add-plugin="wb"/);
  assert.doesNotMatch(html, /data-add-plugin="old"/);
  // 匿名实例装上即可用，不出「添加账号」按钮
  assert.doesNotMatch(html, /data-add-channel="anon"/);
  // 无渠道实例的插件仍保留唯一入口
  assert.match(html, /data-add-plugin="hook"/);
});

test('channel-less installed auth plugin has its own entry and plugin_id flow; channel flow stays intact', async () => {
  const { context, node, calls } = harness();
  await vm.runInContext('loadChannelButtons()', context);
  assert.match(node('#accountAddButtons').innerHTML, /data-add-plugin="hook"/);
  assert.doesNotMatch(node('#accountAddButtons').innerHTML, /data-add-plugin="missing"/);
  assert.match(node('#accountAddButtons').innerHTML, /data-add-channel="old"/);
  await vm.runInContext("openLoginWizard({ pluginID: 'hook' })", context);
  await vm.runInContext('loginBegin()', context);
  assert.ok(calls.some(([url]) => url === '/core/auth/methods?plugin_id=hook'));
  assert.deepEqual(JSON.parse(calls.find(([url]) => url === '/core/auth/begin')[1].body),
    { plugin_id: 'hook', method: 'form', region: '' });
  await vm.runInContext("openLoginWizard('old')", context);
  await vm.runInContext('loginBegin()', context);
  assert.ok(calls.some(([url]) => url === '/core/auth/methods?channel=old'));
  assert.deepEqual(JSON.parse(calls.filter(([url]) => url === '/core/auth/begin')[1][1].body),
    { channel_id: 'old', method: 'form', region: '' });
  await vm.runInContext('loadPluginAuths()', context);
  assert.match(node('#pluginAuths').innerHTML, /&lt;secret>/);
});
