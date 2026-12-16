// Keep a single in-flight turn. If the player types in another box while a
// request is running, use its latest value and the new turn ID after the swap.
(function () {
  "use strict";
  var game = document.getElementById("game");
  var sprint = game.dataset.mode === "sprint";
  var busy = false, timer;
  var pending = new Map(), delays = new Map();

  function clock() {
    clearInterval(timer);
    var label = game.querySelector("#game-clock");
    if (!label) return;
    var end = Date.now() + Number(game.dataset.remaining);
    function tick() {
      var left = Math.max(0, Math.ceil((end - Date.now()) / 1000));
      label.textContent = Math.floor(left / 60) + ":" + String(left % 60).padStart(2, "0");
      if (!left) {
        clearInterval(timer);
        game.querySelector("#game-finish").requestSubmit();
      }
    }
    timer = setInterval(tick, 200);
    tick();
  }

  function queue(slot, action) {
    pending.set(slot, action);
    send();
  }
  document.addEventListener("input", function (ev) {
    var input = ev.target;
    if (!sprint || input.name !== "guess" || !game.contains(input)) return;
    var slot = input.form.dataset.slot;
    clearTimeout(delays.get(slot));
    pending.delete(slot);
    input.form.classList.remove("retry");
    if (ev.isComposing || !input.value.trim()) return;
    delays.set(slot, setTimeout(function () { delays.delete(slot); queue(slot, "auto"); }, 180));
  });
  // Tabbing away or tapping Finish should not strand a final valid answer.
  document.addEventListener("change", function (ev) {
    var input = ev.target;
    if (!sprint || input.name !== "guess" || !game.contains(input) || !input.value.trim()) return;
    var slot = input.form.dataset.slot;
    if (delays.has(slot)) {
      clearTimeout(delays.get(slot));
      delays.delete(slot);
      queue(slot, "auto");
    }
  });
  // Either side can go first. The keyboard uses the same radio buttons
  // as touch. Arrow keys can explore a column before Space confirms.
  document.addEventListener("keydown", function (ev) {
    if (game.dataset.mode !== "pairs" || busy || ev.ctrlKey || ev.altKey || ev.metaKey) return;
    var key = ev.key.toUpperCase();
    if (ev.target.matches(".pairs input")) {
      if (key === "ENTER" || key === " ") {
        ev.preventDefault();
        if (!ev.repeat) ev.target.click();
        return;
      }
      if (key.startsWith("ARROW")) {
        ev.preventDefault();
        var column = Array.from(game.querySelectorAll('.pairs input[name="' + ev.target.name + '"]:enabled'));
        var step = key === "ARROWUP" || key === "ARROWLEFT" ? -1 : 1;
        column[(column.indexOf(ev.target) + step + column.length) % column.length].focus();
        return;
      }
    }
    if (ev.repeat || !/^[1-5A-E]$/.test(key)) return;
    var tile = game.querySelector('[data-pair-key="' + key + '"] input:enabled');
    if (tile) {
      ev.preventDefault();
      tile.click();
    }
  });
  document.addEventListener("click", function (ev) {
    var input = ev.target;
    if (!input.matches(".pairs input") || !game.contains(input)) return;
    if (busy) {
      ev.preventDefault();
      return;
    }
    if (input.form.checkValidity()) input.form.requestSubmit();
  });
  document.addEventListener("submit", function (ev) {
    var form = ev.target;
    // Play again starts a new game with a normal page navigation.
    if (!game.contains(form) || !form.elements.namedItem("turn")) return;
    ev.preventDefault();
    var slot = form.dataset.slot;
    clearTimeout(delays.get(slot));
    delays.delete(slot);
    if (slot === undefined) queue("finish", "finish");
    else if (sprint || !busy) queue(slot, slot === "pairs" ? "pair" : "guess");
  });

  async function send() {
    if (busy || !pending.size) return;
    var slot = pending.keys().next().value;
    var action = pending.get(slot);
    pending.delete(slot);
    var form = game.querySelector(action === "finish" ? "#game-finish" : '[data-slot="' + slot + '"]');
    if (!form) return send();
    busy = true;
    var data = new URLSearchParams(new FormData(form));
    data.set("action", action);
    try {
      var res = await fetch(form.getAttribute("action"), { method: "POST", body: data, headers: { "X-Game-Fragment": "1" } });
      if (res.status === 204) return; // An unfinished word: do not clear it or break the streak.
      if (!res.ok) throw new Error(res.status);
      var doc = new DOMParser().parseFromString(await res.text(), "text/html");
      var next = doc.getElementById("game");
      if (!next) throw new Error("Missing game");
      var focus = next.querySelector('input[name="guess"]');
      if (action === "pair") {
        focus = next.querySelector('.pairs input[name="index"]:not(:disabled)');
      }
      if (sprint) {
        var inputs = Array.from(next.querySelectorAll('input[name="guess"]'));
        inputs.forEach(function (input) {
          var old = document.getElementById(input.id);
          if (old && (input.form.dataset.slot !== slot || old.value !== data.get("guess"))) input.value = old.value;
        });
        var same = next.querySelector('[data-slot="' + slot + '"]');
        if (same) same.classList.add("retry");
        var active = document.activeElement;
        if (active.name === "guess" && active.form !== form) focus = doc.getElementById(active.id);
        else focus = inputs.find(function (input) { return Number(input.form.dataset.slot) >= Number(slot); }) || focus;
      }
      game.replaceWith(next);
      game = next;
      if (focus) focus.focus({ preventScroll: action === "pair" });
      else window.scrollTo(0, 0);
      clock();
    } catch (_) {
      clearInterval(timer);
      pending.clear();
      game.querySelector(".game-message").textContent = "Couldn’t confirm that turn. Reload to see your saved game.";
    } finally {
      busy = false;
      send();
    }
  }
  clock();
})();
