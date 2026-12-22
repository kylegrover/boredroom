// Clear-the-map game. The page carries every place and its accepted names;
// typing a match reveals it. The moves are sent back at the end.
(function () {
  "use strict";
  var root = document.getElementById("board");
  if (!root) return;
  var places = JSON.parse(document.getElementById("board-places").textContent);
  var input = document.getElementById("board-input");
  var count = document.getElementById("board-found");
  var clockEl = document.getElementById("board-clock");
  var labels = root.querySelector(".board-labels");
  var form = document.getElementById("board-form");
  var done = document.getElementById("board-done");
  var giveUp = document.getElementById("board-give-up");
  var check = document.getElementById("board-check");
  var locate = document.getElementById("board-locate");
  var message = document.getElementById("board-message");
  var key = root.querySelector(".board-key");
  var map = root.querySelector(".board-map");
  var ring = root.querySelector(".board-ring");
  var lastMissing = -1;
  var SVG = "http://www.w3.org/2000/svg";

  // Lowercase, no accents or punctuation, "&" as "and", no leading "the".
  function norm(s) {
    return s.normalize("NFD").replace(/[\u0300-\u036f]/g, "").toLowerCase()
      .replace(/&/g, " and ").replace(/['’.]/g, "").replace(/[^a-z0-9]+/g, " ")
      .trim().replace(/^the /, "").replace(/\bsaint\b/g, "st");
  }
  // Edit distance where swapping two neighbouring letters counts as one edit.
  function lev(a, b) {
    var d = [], i, j;
    for (i = 0; i <= a.length; i++) { d[i] = [i]; }
    for (j = 0; j <= b.length; j++) d[0][j] = j;
    for (i = 1; i <= a.length; i++) {
      for (j = 1; j <= b.length; j++) {
        d[i][j] = Math.min(d[i - 1][j] + 1, d[i][j - 1] + 1, d[i - 1][j - 1] + (a[i - 1] === b[j - 1] ? 0 : 1));
        if (i > 1 && j > 1 && a[i - 1] === b[j - 2] && a[i - 2] === b[j - 1]) d[i][j] = Math.min(d[i][j], d[i - 2][j - 2] + 1);
      }
    }
    return d[a.length][b.length];
  }
  // Typos allowed grow with length: none up to 4 letters, one to 8, then two.
  function allowed(n) { return n <= 4 ? 0 : n <= 8 ? 1 : 2; }

  places.forEach(function (p) {
    p.keys = p.accept.map(norm).filter(Boolean);
    p.done = false;
  });

  var start = 0, timer = null, finished = false;
  // Every move, sent with the result.
  var turns = [];
  function log(turn) { turn.ms = Date.now() - start; turns.push(turn); }
  function seconds() { return start ? Math.round((Date.now() - start) / 1000) : 0; }
  function tick() {
    var s = seconds();
    clockEl.textContent = Math.floor(s / 60) + ":" + String(s % 60).padStart(2, "0");
  }

  function shapes(id) { return root.querySelectorAll('[data-place="' + CSS.escape(id) + '"]'); }

  var box = map.getAttribute("viewBox").split(/ +/).map(Number);
  function unit() {
    var size = map.getBoundingClientRect();
    return Math.max(box[2] / (size.width || 700), box[3] / (size.height || 440));
  }
  function unpoint() {
    ring.setAttribute("r", 0);
    map.querySelectorAll(".located").forEach(function (el) { el.classList.remove("located"); });
  }
  function point(p) {
    unpoint();
    if (map.viewport) map.viewport.locate(p);
    shapes(p.id).forEach(function (el) { el.classList.add("located"); });
    ring.setAttribute("cx", p.x);
    ring.setAttribute("cy", p.y);
    ring.setAttribute("r", unit() * 15 / (map.viewport ? map.viewport.zoom : 1));
    if (map.getBoundingClientRect().bottom < 0 || map.getBoundingClientRect().top < -40) map.scrollIntoView({block:"center"});
  }
  function svg(tag, attrs) {
    var el = document.createElementNS(SVG, tag);
    Object.keys(attrs).forEach(function (name) { el.setAttribute(name, attrs[name]); });
    return el;
  }

  // Try the centre first, then nearby callouts. Never cover a neighbour's
  // marker or clip a name at the edge. Every name also has a locator below.
  function layout() {
    var size = unit() * 13 / (map.viewport ? map.viewport.zoom : 1);
    labels.replaceChildren();
    labels.setAttribute("font-size", size);
    var placed = [];
    var lines = svg("g", {});
    labels.appendChild(lines);
    places.forEach(function (p) {
      if (!p.status) return;
      var t = svg("text", {class: p.status});
      t.textContent = p.name;
      labels.appendChild(t);
      var half = (t.getComputedTextLength() / 2) + size * 0.32;
      var margin = size * 0.8;
      var xmin = box[0] + half, xmax = box[0] + box[2] - half;
      if (xmin > xmax) { t.remove(); return; }
      function fits(x, y) {
        if (y < box[1] + margin || y > box[1] + box[3] - margin) return false;
        if (placed.some(function (r) { return Math.abs(x-r.x) < half+r.half && Math.abs(y-r.y) < 2*margin; })) return false;
        return !places.some(function (q) {
          return q !== p && Math.abs(x-q.x) < half+size*0.45 && Math.abs(y-q.y) < size*1.1;
        });
      }
      var offsets = places.length > 25 ? [0, -1.7, 1.7, -3.4, 3.4] : [0, -1.7, 1.7, -3.4, 3.4, -5.1, 5.1, -6.8, 6.8];
      for (var dy of offsets) {
        for (var dx of [0, -half-size, half+size, -half-3*size, half+3*size]) {
          var x = Math.max(xmin, Math.min(xmax, p.x + dx)), y = p.y + dy*size;
          if (!fits(x, y)) continue;
          placed.push({x: x, y: y, half: half});
          t.setAttribute("x", x);
          t.setAttribute("y", y);
          if (dy || Math.abs(p.x-x) > half) {
            lines.appendChild(svg("line", {x1: p.x, y1: p.y, x2: Math.max(x-half+size/2, Math.min(x+half-size/2, p.x)), y2: y}));
          }
          return;
        }
      }
      t.remove();
    });
  }
  if (document.fonts) document.fonts.ready.then(layout);
  window.addEventListener("resize", layout);
  map.addEventListener("zoom", layout);

  function reveal(p, cls) {
    p.done = cls === "found";
    p.status = cls;
    shapes(p.id).forEach(function (el) {
      el.classList.add(cls);
      var title = svg("title", {});
      title.textContent = p.name;
      el.appendChild(title);
      el.addEventListener("click", function () { point(p); message.textContent = p.name; });
    });
    var button = document.createElement("button");
    button.type = "button";
    button.className = cls;
    button.textContent = (p.done ? "✓ " : "Missed: ") + p.name;
    button.addEventListener("click", function () { point(p); message.textContent = p.name; });
    key.appendChild(button);
  }

  // While typing, require an unambiguous full name. In particular, never
  // eat a prefix of a longer name or alias, even if the shorter one is exact.
  function match(text, submit) {
    var g = norm(text);
    if (!g) return null;
    var exact = places.find(function (p) { return p.keys.includes(g); });
    if (exact) {
      if (exact.done) return null;
      if (!submit && places.some(function (p) {
        return p.keys.some(function (k) { return k !== g && k.startsWith(g); });
      })) return null;
      return exact;
    }
    if (!submit) return null;
    var best = Infinity, closest = null;
    places.forEach(function (p) {
      if (p.done) return;
      p.keys.forEach(function (k) {
        if (Math.abs(k.length-g.length) > allowed(k.length)) return;
        var distance = lev(g, k);
        if (distance > allowed(k.length)) return;
        if (distance < best) { closest = p; best = distance; }
        else if (distance === best && closest !== p) closest = null;
      });
    });
    return closest;
  }
  function found() { return places.filter(function (p) { return p.done; }); }
  function finish(gaveUp) {
    if (finished) return;
    finished = true;
    clearInterval(timer);
    tick();
    input.disabled = true;
    giveUp.hidden = check.hidden = locate.hidden = true;
    unpoint();
    places.forEach(function (p) { if (!p.done) reveal(p, "missed"); });
    layout();
    message.textContent = (gaveUp ? "Missed countries are red. " : "Map cleared! ") + "Select a name below to locate it.";
    document.getElementById("board-ids").value = places.map(function (p) { return p.id; }).join(",");
    document.getElementById("board-turns").value = JSON.stringify(turns);
    document.getElementById("board-seconds").value = seconds();
    document.getElementById("board-gave-up").value = gaveUp ? "1" : "";
    // Save now, so leaving the page doesn't lose the game. Done sends the
    // same run again, which is only recorded once.
    if (turns.length && window.fetch) {
      fetch(form.action, {method: "POST", body: new URLSearchParams(new FormData(form)), redirect: "manual", keepalive: true}).catch(function () {});
    }
    done.hidden = false;
    done.focus({preventScroll: true});
  }
  function begin() {
    if (!start) { start = Date.now(); timer = setInterval(tick, 1000); }
  }
  function guess(submit) {
    if (finished || !input.value.trim()) return;
    begin();
    var p = match(input.value, submit);
    if (!p) {
      var typed = norm(input.value);
      if (submit) { log({do: "guess", text: input.value}); message.textContent = "No new match. Try another name."; input.select(); }
      else if (places.some(function (q) { return !q.done && q.keys.includes(typed); })) {
        message.textContent = "Press Enter to accept this name, or keep typing.";
      } else message.textContent = "";
      return;
    }
    unpoint();
    log({do: "name", place: p.id, text: input.value});
    reveal(p, "found");
    layout();
    message.textContent = "✓ " + p.name;
    input.value = "";
    count.textContent = found().length;
    if (found().length === places.length) finish(false);
  }
  input.addEventListener("input", function (ev) { if (!ev.isComposing) guess(false); });
  input.addEventListener("keydown", function (ev) {
    if (ev.key === "Enter" && !ev.isComposing) { ev.preventDefault(); guess(true); }
  });
  check.addEventListener("click", function () { guess(true); input.focus(); });
  locate.addEventListener("click", function () {
    if (finished) return;
    do { lastMissing = (lastMissing + 1) % places.length; } while (places[lastMissing].done);
    begin();
    log({do: "point", place: places[lastMissing].id});
    point(places[lastMissing]);
    message.textContent = "Look inside the blue ring.";
    input.focus({preventScroll: true});
  });
  giveUp.addEventListener("click", function () { finish(true); });
  form.addEventListener("submit", function (ev) { if (!finished) ev.preventDefault(); });
  input.focus({preventScroll: true});
})();
