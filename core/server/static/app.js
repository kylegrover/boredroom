// Small helpers for the card page. htmx does the requests; this adds
// keyboard shortcuts, the reveal step, ordering by taps and map clicks.
(function () {
  "use strict";

  function stage() { return document.getElementById("stage"); }

  function wire(root) {
    // Reveal cards: show the back, then grade.
    root.querySelectorAll(".show-back").forEach(function (b) {
      b.addEventListener("click", function () {
        var form = b.closest("form");
        form.querySelector(".back").hidden = false;
        form.querySelector(".front").hidden = true;
        var good = form.querySelector('.grades .primary');
        if (good) good.focus();
      });
    });

    // Order cards: tap items in order.
    root.querySelectorAll(".ex-order").forEach(function (form) {
      var placed = form.querySelector(".placed");
      var check = form.querySelector('button[type="submit"].primary');
      var items = form.querySelectorAll(".item");
      function update() {
        check.disabled = placed.children.length !== items.length;
      }
      items.forEach(function (it) {
        it.addEventListener("click", function () {
          if (it.classList.contains("used")) return;
          it.classList.add("used");
          var li = document.createElement("li");
          li.textContent = it.textContent;
          var input = document.createElement("input");
          input.type = "hidden"; input.name = "values"; input.value = it.dataset.item;
          li.appendChild(input);
          placed.appendChild(li);
          update();
        });
      });
      form.querySelector(".reset").addEventListener("click", function () {
        placed.innerHTML = "";
        items.forEach(function (it) { it.classList.remove("used"); });
        update();
      });
    });

    // Locate maps: tap a country to answer.
    root.querySelectorAll(".map.clickable").forEach(function (svg) {
      svg.addEventListener("click", function (ev) {
        var t = ev.target.closest("[data-pick]");
        if (!t) return;
        var form = svg.closest("form");
        form.querySelector(".pick-value").value = t.dataset.pick;
        form.requestSubmit();
      });
    });

    // Reading links: record the open without leaving the card.
    root.querySelectorAll("a[data-open]").forEach(function (a) {
      a.addEventListener("click", function () {
        var form = a.closest("form");
        var body = new URLSearchParams();
        body.set("attempt_id", form.querySelector('[name="attempt_id"]').value);
        body.set("action", "open");
        fetch(form.getAttribute("hx-post"), {
          method: "POST", body: body,
          headers: { "X-Requested-By": "page" }, keepalive: true
        });
      });
    });

    // Quick add: show the fields for the chosen kind.
    root.querySelectorAll(".quick-add").forEach(function (form) {
      var sel = form.querySelector('select[name="kind"]');
      function set() {
        form.dataset.kind = sel.value;
        form.querySelectorAll("[data-kinds]").forEach(function (el) {
          el.hidden = el.dataset.kinds.split(" ").indexOf(sel.value) < 0;
        });
      }
      sel.addEventListener("change", set);
      set();
    });

    var focus = root.querySelector("[autofocus]");
    if (focus && window.matchMedia("(hover: hover)").matches) focus.focus();
  }

  document.addEventListener("DOMContentLoaded", function () { wire(document); });
  document.addEventListener("htmx:afterSwap", function (ev) {
    // htmx connects new forms only once the swap settles. Until then a quick
    // Enter or tap would submit natively, reload the page and lose the answer.
    var fresh = stage();
    if (fresh) htmx.process(fresh);
    wire(ev.detail.elt.parentNode || document);
  });

  // The note form is a sibling of the answer form. Don't submit the answer
  // or swap the stage: a half-typed response or ordering must survive.
  document.addEventListener("click", function (ev) {
    if (ev.target.closest("[data-comment]")) {
      var menu = ev.target.closest("details");
      if (menu) menu.open = false;
      var dialog = document.getElementById("card-note");
      dialog.showModal();
      dialog.querySelector("textarea").focus();
    } else if (ev.target.closest("#card-note [data-cancel]")) {
      ev.target.closest("dialog").close();
    }
  });
  document.addEventListener("submit", async function (ev) {
    var form = ev.target;
    if (!form.matches("#card-note form")) return;
    ev.preventDefault();
    var dialog = form.closest("dialog");
    var status = dialog.querySelector('[role="alert"]');
    var text = form.elements.comment;
    if (!text.value.trim()) { status.textContent = "Write something first."; return; }
    var save = form.querySelector(".primary");
    if (save.disabled) return;
    status.textContent = "";
    save.disabled = text.readOnly = true;
    try {
      var res = await fetch(form.action, {
        method: "POST", body: new URLSearchParams(new FormData(form)),
        headers: { "X-Requested-By": "page" }
      });
      if (!res.ok) throw new Error();
      form.reset();
      dialog.close();
      dialog.nextElementSibling.textContent = "Note saved for review.";
    } catch (_) {
      status.textContent = "Could not confirm the save. Your note is still here.";
    } finally {
      save.disabled = text.readOnly = false;
    }
  });

  // Keyboard: 1-4 pick an option or grade, space or enter goes on.
  document.addEventListener("keydown", function (ev) {
    var t = ev.target;
    if (t.closest("dialog, details") || t.hasAttribute("data-comment")) return;
    if (t.tagName === "INPUT" || t.tagName === "TEXTAREA" || t.tagName === "SELECT" || ev.metaKey || ev.ctrlKey || ev.altKey) return;
    var s = stage();
    if (!s) return;
    var key = ev.key === "Enter" ? " " : ev.key;
    var visible = Array.prototype.filter.call(s.querySelectorAll("[data-key]"), function (el) {
      return el.offsetParent !== null && el.dataset.key === key;
    });
    if (visible.length) {
      ev.preventDefault();
      visible[0].click();
    } else if (ev.key === "s") {
      var skip = s.querySelector('button[value="skip"]');
      if (skip) { ev.preventDefault(); skip.click(); }
    }
  });

  // The service worker needs a secure context (https or localhost).
  if ("serviceWorker" in navigator && window.isSecureContext) {
    navigator.serviceWorker.register("/sw.js").catch(function () {});
  }
})();

// Progress bars carry their width as data, since the CSP refuses inline styles.
function sizeBars(root) {
  (root || document).querySelectorAll(".bar span[data-pct]").forEach(function (el) {
    var n = parseFloat(el.getAttribute("data-pct"));
    if (!isNaN(n)) el.style.width = Math.max(0, Math.min(100, n)) + "%";
  });
}
document.addEventListener("DOMContentLoaded", function () { sizeBars(); });
document.addEventListener("htmx:afterSwap", function (e) { sizeBars(e.target); });

// Filter long browse lists as you type; plain text match, accents ignored.
document.addEventListener("DOMContentLoaded", function () {
  document.querySelectorAll("input.note-filter[data-filter]").forEach(function (box) {
    function fold(s) { return s.normalize("NFD").replace(/[\u0300-\u036f]/g, "").toLowerCase(); }
    var rows = document.querySelectorAll(box.getAttribute("data-filter"));
    box.addEventListener("input", function () {
      var q = fold(box.value.trim());
      rows.forEach(function (r) { r.hidden = q !== "" && fold(r.textContent).indexOf(q) < 0; });
    });
  });
});
