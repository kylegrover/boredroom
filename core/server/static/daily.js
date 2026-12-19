// Upgrade the native datalist to direct guesses. A partial name never
// auto-submits: Enter still sends exactly what the player typed.
(function () {
  "use strict";
  const input = document.querySelector('input[list="outline-names"]');
  const picks = document.querySelector(".outline-picks");
  if (!input || !input.list || !picks) return;
  const names = Array.from(input.list.options, option => option.value);
  input.removeAttribute("list");
  const key = s => s.toLowerCase().normalize("NFD").replace(/\p{M}/gu, "").trim();
  input.addEventListener("input", () => {
    picks.replaceChildren();
    const q = key(input.value);
    if (!q) return;
    const matches = names.filter(name => key(name).includes(q));
    matches.sort((a, b) => key(a).indexOf(q) - key(b).indexOf(q));
    for (const name of matches.slice(0, 4)) {
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = name;
      button.setAttribute("aria-label", "Guess " + name);
      button.addEventListener("click", () => {
        input.value = name;
        input.form.requestSubmit(input.form.querySelector('button[value="guess"]'));
      });
      picks.append(button);
    }
  });
  input.form.addEventListener("keydown", ev => {
    if (ev.isComposing || ev.altKey || ev.ctrlKey || ev.metaKey) return;
    const onInput = ev.target === input;
    if (!onInput && !picks.contains(ev.target)) return;
    if (ev.key === "Escape") {
      picks.replaceChildren();
      input.focus();
    } else if (ev.key === "ArrowDown" && picks.firstChild) {
      ev.preventDefault();
      (onInput ? picks.firstChild : ev.target.nextElementSibling || input).focus();
    } else if (ev.key === "ArrowUp" && !onInput) {
      ev.preventDefault();
      (ev.target.previousElementSibling || input).focus();
    }
  });
})();
