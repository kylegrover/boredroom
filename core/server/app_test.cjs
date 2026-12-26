// Run with node --test core/server/app_test.cjs.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const script = fs.readFileSync(require.resolve('./static/app.js'), 'utf8');

test('a new card is connected as soon as it is swapped in, not after it settles', () => {
  const listeners = {}, processed = [];
  const element = () => ({querySelector: () => null, querySelectorAll: () => []});
  const stage = element();
  vm.runInNewContext(script, {
    document: {...element(), getElementById: id => id === 'stage' ? stage : null,
      addEventListener(name, fn) { (listeners[name] ??= []).push(fn); }},
    window: {isSecureContext: false, matchMedia: () => ({matches: false})},
    navigator: {}, htmx: {process: el => processed.push(el)},
  });
  for (const fn of listeners['htmx:afterSwap']) fn({target: stage, detail: {elt: stage}});
  assert.deepEqual(processed, [stage]);
});
