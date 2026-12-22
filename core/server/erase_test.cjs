// Run with node --test core/server/erase_test.cjs. Drives erase.js through its
// own click listener with a tiny fake DOM.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const script = fs.readFileSync(require.resolve('./static/erase.js'), 'utf8');

function game(names) {
  const classes = {};
  function element(id) {
    const cls = new Set();
    return {
      id, value: '', textContent: '', className: '', hidden: false,
      classList: {
        toggle(c, on) { on ? cls.add(c) : cls.delete(c); },
        add(c) { cls.add(c); }, remove(c) { cls.delete(c); }, contains(c) { return cls.has(c); },
      },
      focus() {}, setAttribute(k, v) { this[k] = v; }, getAttribute(k) { return k === 'viewBox' ? '0 0 160 100' : this[k]; },
      addEventListener(key, fn) { this[key] = fn; },
      getBoundingClientRect() { return {width: 800, height: 500}; },
      cls,
    };
  }
  const fields = {};
  const getElementById = id => fields[id] ??= element(id);
  getElementById('board-places').textContent = JSON.stringify(names.map((name, i) =>
    ({id: String(i), name, accept: [name], x: i * 10, y: 20})));
  const shapes = names.map((_, i) => { const el = element(); el['data-place'] = String(i); return el; });
  shapes.forEach(s => { s.closest = () => s; });
  const map = element('map'), ring = element('ring');
  const root = getElementById('erase');
  root.querySelector = sel => sel === '.board-map' ? map : ring;
  root.querySelectorAll = sel => shapes.filter(s => sel.includes('"' + s['data-place'] + '"'));
  vm.runInNewContext(script, {
    document: {getElementById}, CSS: {escape: String}, Math: Object.assign(Object.create(Math), {random: () => 0.999}),
    window: {}, setInterval() {}, clearInterval() {}, setTimeout() {},
  });
  return {
    get target() { return fields['erase-target'].textContent; },
    get count() { return Number(fields['board-found'].textContent); },
    get wrong() { return Number(fields['erase-wrong'].textContent || 0); },
    get message() { return fields['board-message'].textContent; },
    get turns() { return JSON.parse(fields['board-turns'].value).map(t => [t.do, names[t.place], names[t.got]].filter(Boolean).join(' ')); },
    get done() { return !fields['board-done'].hidden; },
    click(name) { const i = names.indexOf(name); map.click({target: shapes[i]}); },
    skip() { fields['erase-skip'].click(); },
    shape(name) { return shapes[names.indexOf(name)].cls; },
    ringed() { return Number(ring.r) > 0; },
  };
}

test('right click erases the place and asks for the next', () => {
  const g = game(['Arland', 'Bovaria', 'Cotia']);
  const first = g.target;
  g.click(first);
  assert.ok(g.shape(first).has('erased'));
  assert.equal(g.count, 1);
  assert.notEqual(g.target, first);
});

test('three wrong clicks ring the place and count it missed', () => {
  const g = game(['Arland', 'Bovaria', 'Cotia']);
  const t = g.target;
  const other = ['Arland', 'Bovaria', 'Cotia'].find(n => n !== t);
  g.click(other); g.click(other);
  assert.match(g.message, /That's .*1 try left/);
  assert.ok(!g.ringed());
  g.click(other);
  assert.ok(g.ringed());
  assert.equal(g.wrong, 3);
  g.click(other); // further wrong clicks don't count while it's shown
  assert.equal(g.wrong, 3);
  g.click(t);
  assert.ok(g.shape(t).has('erased-missed'));
  assert.equal(g.count, 0);
});

test('skip sends the place to the back; clearing everything finishes', () => {
  const names = ['Arland', 'Bovaria'];
  const g = game(names);
  const first = g.target;
  g.skip();
  assert.notEqual(g.target, first);
  g.click(g.target);
  assert.equal(g.target, first);
  g.click(first);
  assert.ok(g.done);
  assert.equal(g.count, 2);
  const second = names.find(n => n !== first);
  assert.deepEqual(g.turns, [`skip ${first}`, `pick ${second} ${second}`, `pick ${first} ${first}`]);
  assert.match(g.message, /Map erased/);
});

test('a place already shown keeps its ring after a skip', () => {
  const names = ['Arland', 'Bovaria'];
  const g = game(names);
  const first = g.target, other = names.find(n => n !== first);
  g.click(other); g.click(other); g.click(other);
  g.skip();
  assert.ok(!g.ringed());
  g.click(other);
  assert.equal(g.target, first);
  assert.ok(g.ringed());
  g.click(first);
  assert.ok(g.done);
  assert.deepEqual(g.turns.slice(3), [`skip ${first}`, `pick ${other} ${other}`, `pick ${first} ${first}`]);
});
