// Run with node --test core/server/viewport_test.cjs. Drives viewport.js
// with a tiny fake SVG: 1 viewBox unit = 2 px at zoom 1.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const script = fs.readFileSync(require.resolve('./static/viewport.js'), 'utf8');

function element(attrs = {}) {
  const listeners = {}, cls = new Set();
  return {
    attrs, listeners, cls, textContent: '', disabled: false,
    getAttribute(k) { return this.attrs[k]; },
    setAttribute(k, v) { this.attrs[k] = String(v); },
    addEventListener(type, fn) { (listeners[type] ??= []).push(fn); },
    dispatchEvent(ev) { (listeners[ev.type] || []).forEach(fn => fn(ev)); },
    classList: { toggle(c, on) { on ? cls.add(c) : cls.delete(c); }, add(c) { cls.add(c); }, remove(c) { cls.delete(c); } },
    setPointerCapture() {},
  };
}

function board() {
  const ring = element({r: '0'});
  const dots = [element({cx: '10', cy: '10', r: '1'}), element({cx: '14', cy: '10', r: '1'}), element({cx: '80', cy: '40', r: '1'})];
  const map = element({viewBox: '0 0 100 50'});
  map.querySelector = () => ring;
  map.querySelectorAll = () => dots;
  // Screen scale follows the zoom: the SVG stays 200 px wide.
  map.getScreenCTM = () => ({a: 200 / Number(map.attrs.viewBox.split(' ')[2])});
  const buttons = [element(), element(), element()];
  const status = element();
  const tools = {querySelectorAll: () => buttons, querySelector: () => status};
  vm.runInNewContext(script, {
    document: {querySelector: sel => sel === '.board-map' ? map : tools},
    window: {addEventListener() {}}, Event: class { constructor(type) { this.type = type; } },
  });
  const [minus, plus, reset] = buttons;
  const box = () => map.attrs.viewBox.split(' ').map(Number);
  const pointer = (type, x, y) => map.dispatchEvent({type, isPrimary: true, button: 0, pointerId: 1, clientX: x, clientY: y});
  const click = () => {
    let stopped = false;
    map.dispatchEvent({type: 'click', stopImmediatePropagation() { stopped = true; }});
    return !stopped;
  };
  return {map, ring, dots, minus, plus, reset, status, box, pointer, click};
}

test('zoom halves the view around its centre and reset restores it', () => {
  const b = board();
  assert.equal(b.minus.disabled, true);
  b.plus.onclick();
  assert.deepEqual(b.box(), [25, 12.5, 50, 25]);
  assert.equal(b.minus.disabled, false);
  assert.match(b.status.textContent, /2×/);
  b.reset.onclick();
  assert.deepEqual(b.box(), [0, 0, 100, 50]);
  assert.equal(b.map.viewport.zoom, 1);
});

test('drag pans the zoomed map, stays inside it and swallows the click', () => {
  const b = board();
  b.plus.onclick();
  b.pointer('pointerdown', 100, 50);
  b.pointer('pointermove', 60, 50); // 40 px = 10 units at 2×
  assert.deepEqual(b.box(), [35, 12.5, 50, 25]);
  b.pointer('pointerup', 60, 50);
  assert.equal(b.click(), false, 'a drag must not count as a map click');
  b.pointer('pointerdown', 0, 0);
  b.pointer('pointermove', 900, 900);
  assert.deepEqual(b.box(), [0, 0, 50, 25]);
  b.pointer('pointerup', 900, 900);
  b.pointer('pointerdown', 10, 10);
  b.pointer('pointerup', 12, 11);
  assert.equal(b.click(), true, 'a small wobble is still a tap');
});

test('no panning at full view, so the page still scrolls', () => {
  const b = board();
  b.pointer('pointerdown', 100, 50);
  b.pointer('pointermove', 20, 50);
  assert.deepEqual(b.box(), [0, 0, 100, 50]);
  assert.equal(b.click(), true);
});

test('locate centres a target when zoomed', () => {
  const b = board();
  b.plus.onclick();
  b.plus.onclick();
  b.map.viewport.locate({x: 80, y: 40});
  assert.deepEqual(b.box(), [67.5, 33.75, 25, 12.5]);
});

test('tiny places get a finger-sized dot without covering neighbours', () => {
  const b = board();
  const r = b.dots.map(d => Number(d.attrs.r));
  assert.equal(r[2], 5, '10 px at 2 px per unit');
  assert.ok(r[0] <= 1.8 && r[1] <= 1.8, 'close neighbours stay apart');
  b.plus.onclick();
  b.plus.onclick();
  assert.equal(Number(b.dots[2].attrs.r), 1.25, 'dots keep their screen size when zoomed');
});
