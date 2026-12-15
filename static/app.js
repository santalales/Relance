// Small progressive enhancement. Every page works without it except the
// one-tap recovery ticks and background saving in the routine editor.
(() => {
  // Done buttons: a tap marks done as planned; a long press (or a
  // right-click) opens the page to log that day's changes.
  let held = null, timer = 0;
  const change = (btn) => { held = btn; location.href = btn.dataset.change; };
  document.addEventListener("pointerdown", (ev) => {
    const btn = ev.target.closest("[data-change]");
    if (!btn || btn.disabled || ev.button !== 0) return;
    held = null;
    timer = setTimeout(() => { if (navigator.vibrate) navigator.vibrate(15); change(btn); }, 500);
  });
  for (const t of ["pointerup", "pointercancel", "pointerleave"]) document.addEventListener(t, () => clearTimeout(timer));
  document.addEventListener("contextmenu", (ev) => {
    const btn = ev.target.closest("[data-change]");
    if (!btn || btn.disabled) return;
    ev.preventDefault();
    clearTimeout(timer);
    change(btn);
  });

  // Recovery ticks: flip at once, save in the background, undo on failure.
  document.addEventListener("click", async (ev) => {
    const btn = ev.target.closest("[data-session]");
    if (!btn || btn.disabled) return;
    if (held === btn) { held = null; ev.preventDefault(); return; } // that was a long press
    const on = btn.getAttribute("aria-pressed") !== "true";
    const set = (v) => {
      btn.classList.toggle("on", v);
      btn.setAttribute("aria-pressed", String(v));
      btn.closest(".tcard")?.classList.toggle("done", v);
    };
    set(on);
    if (navigator.vibrate) navigator.vibrate(8);
    btn.classList.add("pending");
    try {
      const body = new URLSearchParams({ date: btn.dataset.date, session: btn.dataset.session });
      const res = await fetch("/done", { method: "POST", body, credentials: "same-origin" });
      if (!res.ok) throw new Error(res.status);
      set((await res.json()).on);
      if (btn.dataset.reload !== undefined) location.reload();
    } catch {
      set(!on);
    } finally {
      btn.classList.remove("pending");
    }
  });

  // Day and week pages: swipe left or right for the next or previous one.
  const swipe = document.querySelector("[data-swipe]");
  if (swipe) {
    let x0 = null, y0 = 0;
    document.addEventListener("touchstart", (ev) => {
      if (ev.touches.length !== 1 || ev.target.closest("input, select, textarea")) return;
      x0 = ev.touches[0].clientX; y0 = ev.touches[0].clientY;
    }, { passive: true });
    document.addEventListener("touchend", (ev) => {
      if (x0 === null) return;
      const dx = ev.changedTouches[0].clientX - x0, dy = ev.changedTouches[0].clientY - y0;
      x0 = null;
      if (Math.abs(dx) < 70 || Math.abs(dy) > Math.abs(dx) * 0.6) return;
      const link = swipe.querySelector(dx < 0 ? "[data-next]" : "[data-prev]");
      if (link) location.href = link.href;
    }, { passive: true });
  }

  // Day cards open and close.
  document.addEventListener("click", (ev) => {
    const t = ev.target.closest(".ftoggle");
    if (!t || t.disabled) return;
    const open = t.getAttribute("aria-expanded") !== "true";
    t.setAttribute("aria-expanded", String(open));
    t.closest(".fold").classList.toggle("open", open);
  });

  // Confirm destructive buttons.
  document.addEventListener("click", (ev) => {
    const b = ev.target.closest("[data-confirm]");
    if (b && !window.confirm(b.dataset.confirm)) ev.preventDefault();
  });

  // Pickers submit on change.
  document.querySelectorAll("select[data-autosubmit]").forEach((s) =>
    s.addEventListener("change", () => s.form.submit()));
  document.querySelectorAll("form[data-autosubmit]").forEach((f) =>
    f.addEventListener("change", () => f.submit()));

  // Forms marked data-autosave save on every change, without reloading.
  const save = async (form) => {
    form.classList.add("pending");
    try {
      const res = await fetch(form.action, {
        method: "POST", body: new URLSearchParams(new FormData(form)),
        headers: { "X-Autosave": "1" }, credentials: "same-origin",
      });
      if (!res.ok) throw new Error(res.status);
    } catch {
      form.submit(); // fall back to a normal save
    } finally {
      form.classList.remove("pending");
    }
  };
  document.querySelectorAll("form[data-autosave]").forEach((form) => {
    form.addEventListener("change", (ev) => {
      // Schedule: show "times a week" or the day picker.
      if (ev.target.name === "schedule") {
        form.classList.toggle("sched-days", ev.target.value === "days");
        form.classList.toggle("sched-week", ev.target.value !== "days");
      }
      if (form.hasAttribute("data-theme-form")) {
        const t = form.querySelector("input[name=theme]:checked")?.value;
        if (t === "light" || t === "dark") document.documentElement.dataset.theme = t;
        else delete document.documentElement.dataset.theme;
      }
      save(form);
    });
    // Enter in a text field saves in the background too.
    form.addEventListener("submit", (ev) => {
      if (ev.submitter && ev.submitter.formAction && ev.submitter.formAction !== form.action) return;
      ev.preventDefault();
      save(form);
      document.activeElement?.blur?.();
    });
  });

  // +/- steppers: save in the background and update the number in place.
  document.querySelectorAll("form[data-stepper]").forEach((form) => {
    const out = form.querySelector("output");
    const [minus, plus] = form.querySelectorAll("button[name=per_week]");
    const min = Number(form.dataset.min), max = Number(form.dataset.max);
    form.addEventListener("click", async (ev) => {
      const b = ev.target.closest("button[name=per_week]");
      if (!b) return;
      ev.preventDefault();
      const n = Number(b.value);
      if (n < min || n > max) return;
      const data = new URLSearchParams(new FormData(form));
      data.set("per_week", String(n));
      const old = out.textContent;
      const show = (v) => {
        out.textContent = String(v);
        minus.value = String(v - 1); plus.value = String(v + 1);
        minus.disabled = v <= min; plus.disabled = v >= max;
      };
      show(n);
      try {
        const res = await fetch(form.action, { method: "POST", body: data, headers: { "X-Autosave": "1" }, credentials: "same-origin" });
        if (!res.ok) throw new Error(res.status);
      } catch {
        show(Number(old));
      }
    });
  });

  // Set rows: swipe left to reveal Delete, like iOS lists. Delete removes
  // the row at once and renumbers the rest (the form posts the same names).
  const closeRows = (except) => document.querySelectorAll(".setrow.open").forEach((r) => { if (r !== except) r.classList.remove("open"); });
  let sw = null;
  document.addEventListener("touchstart", (ev) => {
    const row = ev.target.closest(".setrow");
    if (!row || ev.target.closest(".setdel")) { if (!ev.target.closest(".setrow.open")) closeRows(); return; }
    if (row.querySelector(".setdel").disabled) return;
    sw = { row, x: ev.touches[0].clientX, y: ev.touches[0].clientY, dx: 0, on: false, open: row.classList.contains("open") };
  }, { passive: true });
  document.addEventListener("touchmove", (ev) => {
    if (!sw) return;
    const dx = ev.touches[0].clientX - sw.x, dy = ev.touches[0].clientY - sw.y;
    if (!sw.on) {
      if (Math.abs(dx) < 8 && Math.abs(dy) < 8) return;
      if (Math.abs(dy) > Math.abs(dx)) { sw = null; return; } // scrolling
      sw.on = true; closeRows(sw.row); sw.row.classList.add("dragging");
    }
    sw.dx = Math.max(-120, Math.min(0, dx + (sw.open ? -88 : 0)));
    sw.row.querySelector(".setfront").style.transform = `translateX(${sw.dx}px)`;
  }, { passive: true });
  document.addEventListener("touchend", () => {
    if (!sw) return;
    const { row, on, dx } = sw;
    sw = null;
    if (!on) return;
    row.classList.remove("dragging");
    row.querySelector(".setfront").style.transform = "";
    row.classList.toggle("open", dx < -44);
  });
  document.addEventListener("click", (ev) => {
    const del = ev.target.closest(".setdel");
    if (!del) return;
    const sets = del.closest("[data-sets]");
    const rows = sets.querySelectorAll(".setrow");
    if (rows.length < 2) return;
    ev.preventDefault();
    del.closest(".setrow").remove();
    const id = sets.dataset.sets;
    const left = sets.querySelectorAll(".setrow");
    left.forEach((row, i) => {
      const n = i + 1;
      row.querySelector(".sn").textContent = n;
      const [w, r] = row.querySelectorAll("input");
      w.name = `w_${id}_${n}`; r.name = `r_${id}_${n}`;
      w.setAttribute("aria-label", w.getAttribute("aria-label").replace(/set \d+/, `set ${n}`));
      r.setAttribute("aria-label", r.getAttribute("aria-label").replace(/set \d+/, `set ${n}`));
      const b = row.querySelector(".setdel");
      b.value = `unset:${id}:${n}`;
      b.setAttribute("aria-label", b.getAttribute("aria-label").replace(/set \d+/, `set ${n}`));
      b.disabled = left.length < 2;
    });
    sets.closest("fieldset").querySelector(`input[name="n_${id}"]`).value = left.length;
    if (navigator.vibrate) navigator.vibrate(10);
  });

  // Select the whole value when tapping a number field, so typing replaces it.
  document.addEventListener("focusin", (ev) => {
    const el = ev.target;
    if (el.matches?.(".sets input, .num")) setTimeout(() => el.select(), 0);
  });

  // Progress exercises: search, filter by category, tap to add or remove.
  const search = document.querySelector("[data-search]");
  if (search) {
    const results = document.querySelector(".results");
    const chosen = document.querySelector(".pchosen");
    let cat = "";
    const filter = () => {
      const q = search.value.trim().toLowerCase();
      results.querySelectorAll(".result").forEach((b) => {
        const match = (!q || b.dataset.name.toLowerCase().includes(q)) && (!cat || b.dataset.cat === cat);
        b.classList.toggle("filtered", !match);
      });
    };
    search.addEventListener("input", filter);
    document.querySelectorAll(".cat").forEach((c) => c.addEventListener("click", () => {
      cat = c.dataset.cat;
      document.querySelectorAll(".cat").forEach((x) => x.classList.toggle("on", x === c));
      filter();
    }));
    const post = (data) => fetch("/settings/progress", {
      method: "POST", body: new URLSearchParams(data), headers: { "X-Autosave": "1" }, credentials: "same-origin",
    });
    results.addEventListener("click", async (ev) => {
      const b = ev.target.closest(".result");
      if (!b) return;
      ev.preventDefault();
      b.hidden = true;
      const chip = document.createElement("button");
      chip.type = "submit"; chip.className = "chip on"; chip.name = "remove"; chip.value = b.value;
      chip.setAttribute("aria-label", "Remove " + b.dataset.name);
      chip.textContent = b.dataset.name + " ";
      const x = document.createElement("span"); x.textContent = "✕"; x.setAttribute("aria-hidden", "true");
      chip.append(x);
      chosen.append(chip);
      search.value = ""; filter();
      if (!(await post({ add: b.value })).ok) { chip.remove(); b.hidden = false; }
    });
    chosen.addEventListener("click", async (ev) => {
      const c = ev.target.closest("button");
      if (!c) return;
      ev.preventDefault();
      c.remove();
      const r = results.querySelector(`.result[value="${c.value}"]`);
      if (r) r.hidden = false;
      if (!(await post({ remove: c.value })).ok) location.reload();
    });
  }

  if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js").catch(() => {});
})();
