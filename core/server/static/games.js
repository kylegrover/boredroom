// Forms work without JS. Keep the sprint clock and keyboard focus across turns.
(function () {
  "use strict";
  var game = document.getElementById("game");
  var busy = false, timer;

  function clock() {
    clearInterval(timer);
    var label = game.querySelector("#game-clock");
    if (!label) return;
    var end = Date.now() + Number(game.dataset.remaining);
    function tick() {
      var left = Math.max(0, Math.ceil((end - Date.now()) / 1000));
      label.textContent = Math.floor(left / 60) + ":" + String(left % 60).padStart(2, "0");
      if (!left && !busy) {
        clearInterval(timer);
        game.querySelector("#game-finish").requestSubmit();
      }
    }
    timer = setInterval(tick, 200);
    tick();
  }

  document.addEventListener("submit", async function (event) {
    var form = event.target;
    if (!game.contains(form)) return;
    event.preventDefault();
    if (busy) return;
    busy = true;
    var slot = form.dataset.slot;
    var data = new URLSearchParams(new FormData(form));
    try {
      var res = await fetch(form.getAttribute("action"), { method: "POST", body: data, headers: { "X-Game-Fragment": "1" } });
      if (!res.ok) throw new Error(res.status);
      var doc = new DOMParser().parseFromString(await res.text(), "text/html");
      var next = doc.getElementById("game");
      if (!next) throw new Error("Missing game");
      var sprint = game.dataset.mode === "sprint";
      var focus = next.querySelector('input[name="guess"]');
      if (sprint) {
        var inputs = Array.from(next.querySelectorAll('input[name="guess"]'));
        inputs.forEach(function (input) {
          var old = document.getElementById(input.id);
          if (old && input.form.dataset.slot !== slot) input.value = old.value;
        });
        var same = next.querySelector('[data-slot="' + slot + '"]');
        if (same) same.classList.add("retry");
        var active = document.activeElement;
        if (active.name === "guess" && active.form !== form) focus = doc.getElementById(active.id);
        else focus = inputs.find(function (input) { return Number(input.form.dataset.slot) >= Number(slot); }) || focus;
      }
      game.replaceWith(next);
      game = next;
      if (focus) focus.focus();
      else window.scrollTo(0, 0);
      busy = false;
      clock();
    } catch (_) {
      clearInterval(timer);
      busy = false;
      game.querySelector(".game-message").textContent = "Couldn’t confirm that turn. Reload to see your saved game.";
    }
  });
  clock();
})();
