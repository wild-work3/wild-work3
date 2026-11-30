const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const css = fs.readFileSync(path.join(__dirname, 'shell.css'), 'utf8');
const html = fs.readFileSync(path.join(__dirname, 'index.html'), 'utf8');

function declarations(selector) {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const match = css.match(new RegExp(`(?:^|\\n)${escaped}\\s*\\{([^}]*)\\}`, 'm'));
  assert.ok(match, `missing ${selector} rule`);
  return match[1];
}

test('settings iframe fills the remaining dialog height instead of using a capped frame', () => {
  assert.match(html, /id="settingsOverlay"[\s\S]*?class="overlay-box wide"[\s\S]*?class="frame-wrap setframe"[\s\S]*?id="setFrame"/);
  const dialog = declarations('#settingsOverlay .overlay-box');
  assert.match(dialog, /display:\s*flex\s*;/);
  assert.match(dialog, /flex-direction:\s*column\s*;/);
  assert.match(dialog, /height:\s*min\([^;]*100dvh[^;]*\)\s*;/);
  const frame = declarations('.setframe');
  assert.match(frame, /flex:\s*1 1 auto\s*;/);
  assert.match(frame, /min-height:\s*0\s*;/);
  assert.doesNotMatch(frame, /max-height:/);
  assert.match(declarations('.frame'), /height:\s*100%\s*;/);
});
