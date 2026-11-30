// Run: node --test core/internal/api/web/models.test.cjs
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');

const source = fs.readFileSync(path.join(__dirname, 'app.js'), 'utf8');

function harness() {
  const nodes = new Map();
  const node = (id) => {
    if (!nodes.has(id)) nodes.set(id, {
      id, innerHTML: '', dataset: {}, classList: { toggle() {}, remove() {}, add() {} },
      addEventListener(type, fn) { this[type] = fn; },
    });
    return nodes.get(id);
  };
  const calls = [];
  const context = vm.createContext({
    $$: node, $$all: () => [], location: { hash: '#models' }, window: { addEventListener() {}, self: {}, top: {} },
    document: { documentElement: { classList: { add() {}, remove() {} } } },
    safe: (p) => p, api: async (url, opts) => {
      calls.push(url);
      if (url === '/core/fees') return [
        { channel: 'one', name: 'One', models: [{ id: 'm1' }] },
        { channel: 'two', name: 'Two', models: [] },
      ];
      if (url === '/core/channels') return [{ channel_id: 'one' }, { channel_id: 'two' }];
      if (opts?.method === 'POST') return { ok: true };
      throw Error(url);
    },
    state: {}, chOrder: () => 0, chName: (v) => v, chColor: () => '',
    toast: () => {}, avatar: () => '', esc: (v) => String(v), fmt: { num: String },
    fmtTokensCompact: String, svgIcon: () => '', navigator: { clipboard: { writeText: async () => {} } },
  });
  const start = source.indexOf('function switchTab(name)');
  const end = source.indexOf('// ---------- Tab: 账号管理 ----------', start);
  const feesStart = source.indexOf('let feesData =');
  const feesEnd = source.indexOf('// ---------- 模型查找弹层', feesStart);
  vm.runInContext(source.slice(start, end) + '\n' + source.slice(feesStart, feesEnd), context);
  return { context, node, calls };
}

test('#models opens fees and switching to an empty channel refreshes that channel', async () => {
  const { context, node, calls } = harness();
  await vm.runInContext('routeFromHash(); loadFees()', context);
  assert.match(node('#feeList').innerHTML, /m1/);
  node('#feeTabs').click({ target: { closest: () => ({ dataset: { feech: 'two' } }) } });
  await new Promise((resolve) => setImmediate(resolve));
  assert.match(node('#feeList').innerHTML, /Two/);
  assert.ok(calls.includes('/core/channels/two/models/refresh'));
});
