// Run with node --test core/server/board_test.cjs. Drive the actual input
// listeners, character by character: pasting whole names hides prefix bugs.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const script = fs.readFileSync(require.resolve('./static/board.js'), 'utf8');

function board(names) {
  function element() {
    return {
      value: '', textContent: '', focus() {}, setAttribute() {}, replaceChildren() {},
      appendChild() {}, addEventListener(key, fn) { this[key] = fn; },
      getAttribute() { return '0 0 160 100'; }, getComputedTextLength() { return 6; },
      getBoundingClientRect() { return {width: 800, height: 500}; },
      querySelector: element, querySelectorAll() { return []; },
    };
  }
  const fields = {};
  const getElementById = id => fields[id] ??= element();
  getElementById('board-places').textContent = JSON.stringify(names.map((name, i) =>
    ({id: String(i), name, accept: [name], x: i * 10, y: 20})));
  vm.runInNewContext(script, {
    document: {getElementById, createElement: element, createElementNS: element},
    window: element(), CSS: {escape: String}, setInterval() {}, clearInterval() {},
  });
  const input = fields['board-input'];
  return {
    type(s) { for (const c of s) { input.value += c; input.input({}); } return input.value; },
    enter() { input.keydown({key: 'Enter', preventDefault() {}}); },
    get count() { return Number(fields['board-found'].textContent); },
  };
}

test('full names do not leave trailing letters, even with shorter neighbours', () => {
  const b = board(['Arden', 'Ardenia', 'Selvia']);
  assert.equal(b.type('Arde'), 'Arde');
  assert.equal(b.type('n'), 'Arden');
  assert.equal(b.type('ia'), '');
  assert.equal(b.count, 1);
  b.type('Arden');
  b.enter();
  assert.equal(b.count, 2);
  assert.equal(b.type('Selvi'), 'Selvi');
  assert.equal(b.type('a'), '');
  assert.equal(b.count, 3);
});

test('typos require an explicit check', () => {
  const b = board(['Selvia']);
  assert.equal(b.type('Sevlia'), 'Sevlia');
  assert.equal(b.count, 0);
  b.enter();
  assert.equal(b.count, 1);
});
