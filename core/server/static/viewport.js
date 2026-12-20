// Shared by Name and Erase. Change the SVG camera, not the game coordinates.
(function () {
  "use strict";
  const map = document.querySelector(".board-map");
  const tools = document.querySelector(".map-zoom");
  if (!map || !tools) return;
  const [minus, plus, reset] = tools.querySelectorAll("button");
  const status = tools.querySelector("span");
  const ring = map.querySelector(".board-ring");
  const [left, top, width, height] = map.getAttribute("viewBox").split(/ +/).map(Number);
  const dots = Array.from(map.querySelectorAll(".dot"), el => ({
    el, x: +el.getAttribute("cx"), y: +el.getAttribute("cy")
  }));
  const clamp = (v, min, max) => Math.max(min, Math.min(max, v));
  let cx, cy, drag, moved = false;
  const camera = map.viewport = { zoom: 1, locate: p => pan(p.x, p.y) };

  function pan(x, y) {
    const w = width / camera.zoom, h = height / camera.zoom;
    cx = clamp(x, left + w/2, left + width - w/2);
    cy = clamp(y, top + h/2, top + height - h/2);
    map.setAttribute("viewBox", [cx-w/2, cy-h/2, w, h].join(" "));
  }
  function sizeMarkers() {
    const scale = map.getScreenCTM()?.a;
    if (!scale) return;
    if (+ring.getAttribute("r")) ring.setAttribute("r", 15 / scale);
    // Keep little islands tappable without hiding a nearby marker. Zooming
    // separates close neighbours rather than enlarging the dots over them.
    for (const dot of dots) {
      let r = 10 / scale;
      for (const other of dots) {
        if (other !== dot) r = Math.min(r, .45 * Math.hypot(dot.x-other.x, dot.y-other.y));
      }
      dot.el.setAttribute("r", r);
    }
  }
  function zoom(level) {
    camera.zoom = clamp(level, 1, 8);
    const active = camera.zoom > 1;
    map.classList.toggle("zoomed", active);
    pan(cx, cy);
    minus.disabled = reset.disabled = !active;
    plus.disabled = camera.zoom === 8;
    status.textContent = active ? camera.zoom + "× · Drag to pan" : "Zoom in to drag the map";
    sizeMarkers();
    map.dispatchEvent(new Event("zoom"));
  }
  minus.onclick = () => zoom(camera.zoom / 2);
  plus.onclick = () => zoom(camera.zoom * 2);
  reset.onclick = () => zoom(1);
  cx = left + width/2;
  cy = top + height/2;
  zoom(1);
  window.addEventListener("resize", sizeMarkers);

  map.addEventListener("pointerdown", e => {
    if (!e.isPrimary || e.button !== 0) return;
    moved = false;
    if (camera.zoom > 1) drag = { id: e.pointerId, x: e.clientX, y: e.clientY, cx, cy };
  });
  map.addEventListener("pointermove", e => {
    if (!drag || drag.id !== e.pointerId) return;
    const dx = e.clientX - drag.x, dy = e.clientY - drag.y;
    if (!moved && Math.hypot(dx, dy) < 6) return;
    if (!moved) {
      moved = true;
      map.setPointerCapture(e.pointerId);
      map.classList.add("dragging");
    }
    const scale = map.getScreenCTM().a;
    pan(drag.cx - dx/scale, drag.cy - dy/scale);
  });
  function release(e) {
    if (!drag || drag.id !== e.pointerId) return;
    drag = null;
    map.classList.remove("dragging");
  }
  map.addEventListener("pointerup", release);
  map.addEventListener("pointercancel", release);
  map.addEventListener("click", e => {
    if (moved) e.stopImmediatePropagation();
  }, true);
})();
