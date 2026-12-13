// Clear-the-map game. The page carries every place and its accepted names;
// typing a match reveals it. Only the result is sent back.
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
  var missedList = document.getElementById("board-missed");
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
  function seconds() { return start ? Math.round((Date.now() - start) / 1000) : 0; }
  function tick() {
    var s = seconds();
    clockEl.textContent = Math.floor(s / 60) + ":" + String(s % 60).padStart(2, "0");
  }

  function shapes(id) { return root.querySelectorAll('[data-place="' + CSS.escape(id) + '"]'); }

  function label(p, cls) {
    var t = document.createElementNS(SVG, "text");
    t.setAttribute("x", p.x);
    t.setAttribute("y", p.y);
    t.setAttribute("class", cls);
    t.textContent = p.name;
    labels.appendChild(t);
  }

  function reveal(p, cls) {
    p.done = cls === "found";
    shapes(p.id).forEach(function (el) { el.classList.add(cls); });
    label(p, "label " + cls);
  }

  function match(text) {
    var g = norm(text);
    if (!g) return null;
    var exact = null, close = null;
    places.forEach(function (p) {
      if (p.done || exact) return;
      p.keys.forEach(function (k) {
        if (k === g) exact = p;
        // Fuzzy only once the typed text is nearly as long as the name, so
        // "nig" doesn't grab Niger before you finish "Nigeria".
        else if (!close && g.length >= k.length - 1 && lev(g, k) <= allowed(k.length)) close = p;
      });
    });
    return exact || close;
  }

  function found() { return places.filter(function (p) { return p.done; }); }

  function finish(gaveUp) {
    if (finished) return;
    finished = true;
    clearInterval(timer);
    tick();
    input.disabled = true;
    giveUp.hidden = true;
    var missed = places.filter(function (p) { return !p.done; });
    missed.forEach(function (p) { reveal(p, "missed"); });
    if (missed.length) {
      missedList.hidden = false;
      missed.forEach(function (p) {
        var li = document.createElement("li");
        li.textContent = p.name;
        missedList.appendChild(li);
      });
    }
    document.getElementById("board-found-ids").value = found().map(function (p) { return p.id; }).join(",");
    document.getElementById("board-seconds").value = seconds();
    document.getElementById("board-gave-up").value = gaveUp ? "1" : "";
    done.hidden = false;
    done.focus();
  }

  input.addEventListener("input", function () {
    if (finished) return;
    if (!start) { start = Date.now(); timer = setInterval(tick, 1000); }
    var p = match(input.value);
    if (!p) return;
    reveal(p, "found");
    input.value = "";
    count.textContent = found().length;
    if (found().length === places.length) finish(false);
  });
  giveUp.addEventListener("click", function () { finish(true); });
  form.addEventListener("submit", function (ev) { if (!finished) ev.preventDefault(); });
  input.focus();
})();
