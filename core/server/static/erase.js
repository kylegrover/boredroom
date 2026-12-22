// Erase the map. The page names one place at a time; clicking it removes it
// from the map. Three wrong clicks show where it is and count it as missed.
// The moves are sent back at the end.
(function () {
  "use strict";
  var root = document.getElementById("erase");
  if (!root) return;
  var places = JSON.parse(document.getElementById("board-places").textContent);
  var target = document.getElementById("erase-target");
  var count = document.getElementById("board-found");
  var wrongEl = document.getElementById("erase-wrong");
  var clockEl = document.getElementById("board-clock");
  var message = document.getElementById("board-message");
  var form = document.getElementById("board-form");
  var done = document.getElementById("board-done");
  var giveUp = document.getElementById("board-give-up");
  var skip = document.getElementById("erase-skip");
  var map = root.querySelector(".board-map");
  var ring = root.querySelector(".board-ring");
  var TRIES = 3;

  var byId = {};
  places.forEach(function (p) { byId[p.id] = p; p.misses = 0; });
  // Shuffle so every game asks in a new order.
  var queue = places.slice();
  for (var i = queue.length - 1; i > 0; i--) {
    var j = Math.floor(Math.random() * (i + 1));
    var t = queue[i]; queue[i] = queue[j]; queue[j] = t;
  }
  var cleared = [], missed = [], wrong = 0;
  var start = 0, timer = null, finished = false, flash = null;

  // Every move, sent with the result.
  var turns = [];
  function log(turn) { turn.ms = Date.now() - start; turns.push(turn); }
  function begin() {
    if (!start) { start = Date.now(); timer = setInterval(tick, 1000); }
  }
  function seconds() { return start ? Math.round((Date.now() - start) / 1000) : 0; }
  function tick() {
    var s = seconds();
    clockEl.textContent = Math.floor(s / 60) + ":" + String(s % 60).padStart(2, "0");
  }
  function shapes(id) { return root.querySelectorAll('[data-place="' + CSS.escape(id) + '"]'); }
  function mark(id, cls, on) { shapes(id).forEach(function (el) { el.classList.toggle(cls, on); }); }

  var box = map.getAttribute("viewBox").split(/ +/).map(Number);
  function unit() {
    var size = map.getBoundingClientRect();
    return Math.max(box[2] / (size.width || 700), box[3] / (size.height || 440));
  }
  function point(p) {
    if (map.viewport) map.viewport.locate(p);
    ring.setAttribute("cx", p.x);
    ring.setAttribute("cy", p.y);
    ring.setAttribute("r", unit() * 15 / (map.viewport ? map.viewport.zoom : 1));
  }
  function unpoint() { ring.setAttribute("r", 0); }

  function plural(n, one, many) { return n + " " + (n === 1 ? one : many); }
  function ask() {
    unpoint();
    count.textContent = cleared.length;
    if (!queue.length) { finish(false); return; }
    target.textContent = queue[0].name;
    if (queue[0].misses >= TRIES) { mark(queue[0].id, "reveal", true); point(queue[0]); }
  }
  // Take the current place off the map and move on.
  function erase(p, ok) {
    queue.shift();
    (ok ? cleared : missed).push(p.id);
    mark(p.id, "reveal", false);
    mark(p.id, ok ? "erased" : "erased-missed", true);
    ask();
  }

  function clickPlace(id) {
    if (finished || !queue.length) return;
    begin();
    var p = queue[0];
    if (id === p.id) {
      log({do: "pick", place: p.id, got: id});
      message.textContent = "✓ " + p.name;
      message.className = "hit";
      erase(p, p.misses < TRIES);
      return;
    }
    if (p.misses >= TRIES) { message.textContent = "Click the ringed place to go on."; return; }
    log({do: "pick", place: p.id, got: id});
    wrong++;
    wrongEl.textContent = wrong;
    p.misses++;
    var other = byId[id];
    if (flash) mark(flash, "wrong", false);
    if (other) { mark(id, "wrong", true); flash = id; setTimeout(function () { mark(id, "wrong", false); }, 700); }
    message.className = "miss";
    if (p.misses >= TRIES) {
      message.textContent = (other ? "That's " + other.name + ". " : "") + p.name + " is in the ring: click it to go on.";
      mark(p.id, "reveal", true);
      point(p);
    } else {
      message.textContent = (other ? "That's " + other.name + "." : "Not there.") + " " + (TRIES - p.misses) + (TRIES - p.misses === 1 ? " try" : " tries") + " left.";
    }
  }

  map.addEventListener("click", function (ev) {
    var el = ev.target.closest && ev.target.closest("[data-place]");
    if (!el || el.classList.contains("erased") || el.classList.contains("erased-missed")) return;
    clickPlace(el.getAttribute("data-place"));
  });
  // Skip moves the current place to the back of the line; nothing is lost.
  skip.addEventListener("click", function () {
    if (finished || queue.length < 2) return;
    begin();
    var p = queue.shift();
    log({do: "skip", place: p.id});
    mark(p.id, "reveal", false);
    queue.push(p);
    message.textContent = "Skipped " + p.name + "; it'll come back.";
    message.className = "";
    ask();
  });

  function finish(gaveUp) {
    if (finished) return;
    finished = true;
    clearInterval(timer);
    tick();
    unpoint();
    queue.forEach(function (p) { missed.push(p.id); mark(p.id, "missed", true); });
    queue = [];
    target.textContent = "done";
    skip.hidden = giveUp.hidden = true;
    message.className = "";
    message.textContent = gaveUp ? "The places you didn't get are red." :
      "Map erased! " + cleared.length + " of " + places.length + " within three tries, " + plural(wrong, "wrong click", "wrong clicks") + ".";
    root.classList.add("finished");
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
  giveUp.addEventListener("click", function () { finish(true); });
  form.addEventListener("submit", function (ev) { if (!finished) ev.preventDefault(); });
  ask();
})();
