(() => {
  const tip = document.getElementById("tip");
  const body = document.body;
  let pinned = null;

  // The page reads without this script: native title tooltips stand in.
  // With it, titles move aside so the richer tooltip is the only one.
  for (const el of document.querySelectorAll("[title][data-tv]")) {
    el.setAttribute("aria-label", el.title);
    el.removeAttribute("title");
  }

  function show(el, x, y) {
    const v = document.createElement("strong");
    v.textContent = el.dataset.tv;
    const l = document.createElement("span");
    l.textContent = el.dataset.tl;
    tip.replaceChildren(v, l);
    if (el.dataset.tx) {
      const d = document.createElement("span");
      d.textContent = el.dataset.tx;
      tip.append(d);
    }
    tip.hidden = false;
    const w = tip.offsetWidth, h = tip.offsetHeight;
    let left = x + 14, top = y + 14;
    if (left + w > innerWidth - 8) left = Math.max(8, x - w - 14);
    if (top + h > innerHeight - 8) top = Math.max(8, y - h - 14);
    tip.style.left = left + "px";
    tip.style.top = top + "px";
  }

  function hide() { tip.hidden = true; }

  function highlight(slot) {
    if (slot == null) delete body.dataset.hl;
    else body.dataset.hl = slot;
  }

  document.addEventListener("pointermove", (e) => {
    const el = e.target.closest("[data-tv]");
    if (el) show(el, e.clientX, e.clientY);
    else hide();
    const mark = e.target.closest("[data-slot]");
    highlight(mark ? mark.dataset.slot : pinned);
  });
  document.addEventListener("pointerleave", () => { hide(); highlight(pinned); });

  document.addEventListener("focusin", (e) => {
    const el = e.target.closest("[data-tv]");
    if (!el) return hide();
    const r = el.getBoundingClientRect();
    show(el, r.left + r.width / 2, r.bottom - 10);
    if (el.dataset.slot) highlight(el.dataset.slot);
  });
  document.addEventListener("focusout", () => { hide(); highlight(pinned); });

  for (const key of document.querySelectorAll(".key")) {
    key.addEventListener("click", () => {
      pinned = pinned === key.dataset.slot ? null : key.dataset.slot;
      for (const k of document.querySelectorAll(".key")) {
        k.setAttribute("aria-pressed", String(k.dataset.slot === pinned));
      }
      highlight(pinned);
    });
  }
})();
