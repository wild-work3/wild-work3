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
      if (url === '/core/channels') return [{ channel_id: 'old', plugin_id: 'old', enabled: true, add_accounts: true, capabilities: ['auth.begin'] }];
      if (url === '/core/plugins') return [
        { plugin_id: 'old', installed: true },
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
