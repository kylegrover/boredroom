// Switch subjects and look up one country without reloading the map.
(function () {
  "use strict";
  const root = document.getElementById("world");
  const data = JSON.parse(document.getElementById("world-data").textContent);
  const map = root.querySelector(".world-map");
  const marks = Array.from(map.querySelectorAll("[data-place]"));
  const specks = marks.filter(el => el.classList.contains("speck"));
  const panel = root.querySelector(".world-place");
  const states = Object.keys(data.labels);

  function link(id, text) {
    const a = document.createElement("a");
    a.href = "/world/" + encodeURIComponent(id);
    a.textContent = text;
    return a;
  }

  function show(id) {
    const layer = data.layers.find(l => l.ID === id);
    if (!layer) return;
    root.dataset.layer = id;
    for (const el of marks) {
      el.classList.remove("none", ...states);
      el.classList.add(data.places[el.dataset.place].states[id] || "none");
    }
    for (const a of root.querySelectorAll(".world-layers a")) {
      if (a.dataset.layer === id) a.setAttribute("aria-current", "true");
      else a.removeAttribute("aria-current");
    }
    for (const el of root.querySelectorAll("[data-count]")) el.textContent = layer.Counts[el.dataset.count] || 0;
    for (const list of root.querySelectorAll("[data-list]")) {
      const found = Object.entries(data.places).filter(([, p]) => p.states[id] === list.dataset.list).sort(([, a], [, b]) => a.name.localeCompare(b.name));
      list.querySelector("p").replaceChildren(...found.flatMap(([key, p]) => [link(key, p.name), " "]));
    }
    root.querySelector('input[name="topic"]').value = id;
    root.querySelector(".world-title").textContent = layer.Title;
  }
  root.querySelector(".world-layers").addEventListener("click", ev => {
    const a = ev.target.closest("a");
    if (!a || ev.ctrlKey || ev.metaKey || ev.shiftKey) return;
    ev.preventDefault();
    show(a.dataset.layer);
    history.replaceState(null, "", a.href);
  });

  map.addEventListener("click", ev => {
    const id = ev.target.dataset && ev.target.dataset.place;
    if (!id) return;
    const place = data.places[id];
    for (const el of marks) el.classList.toggle("chosen", el.dataset.place === id);
    const title = document.createElement("h2"), list = document.createElement("ul");
    title.textContent = place.name;
    for (const layer of data.layers) {
      if (!place.states[layer.ID]) continue;
      const li = document.createElement("li"), b = document.createElement("b");
      b.textContent = layer.Title + ": ";
      li.append(b, data.labels[place.states[layer.ID]]);
      list.append(li);
    }
    if (!list.children.length) list.append("No cards about this one yet.");
    panel.replaceChildren(title, list, link(id, "More about " + place.name + " →"));
  });

  // Tiny countries get a dot that keeps its size on screen.
  function size() {
    const scale = map.getScreenCTM()?.a;
    if (scale) for (const el of specks) el.setAttribute("r", (map.clientWidth < 600 ? 3 : 4) * Math.min(2, Math.sqrt(map.viewport?.zoom || 1)) / scale);
  }
  map.addEventListener("zoom", size);
  window.addEventListener("resize", size);
  size();
})();
