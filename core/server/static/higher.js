// Up and down arrows answer; a second press can't land on the next pair.
(function () {
  "use strict";
  const form = document.querySelector(".higher-pair");
  if (!form) return;
  let sent = false;
  form.addEventListener("submit", ev => {
    if (sent) ev.preventDefault();
    sent = true;
  });
  window.addEventListener("pageshow", () => { sent = false; });
  document.addEventListener("keydown", ev => {
    if (ev.repeat || ev.altKey || ev.ctrlKey || ev.metaKey || ev.shiftKey) return;
    const button = form.querySelector('button[data-key="' + CSS.escape(ev.key) + '"]');
    if (!button) return;
    ev.preventDefault();
    form.requestSubmit(button);
  });
})();
