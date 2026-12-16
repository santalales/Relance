// Small progressive enhancement. Every page works without it except the
// one-tap recovery ticks and background saving in the routine editor.
(() => {
  // Recovery ticks: flip at once, save in the background, undo on failure.
  document.addEventListener("click", async (ev) => {
    const btn = ev.target.closest("[data-session]");
    if (!btn || btn.disabled) return;
    const on = btn.getAttribute("aria-pressed") !== "true";
    if (!on && btn.dataset.undo && !window.confirm(btn.dataset.undo)) return; // unticking asks first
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

  // Sets: Add Set copies the last row below it; the ✕ removes the last row.
  // Both work in place (the form posts the same names); only the last row
  // has the ✕, and only while there is more than one set.
  const fixSets = (sets) => {
    const rows = sets.querySelectorAll(".setrow");
    const id = sets.dataset.sets;
    let x = sets.querySelector(".setdel");
    rows.forEach((row) => { if (!row.lastElementChild.matches(".setdel")) return; row.lastElementChild.replaceWith(document.createElement("span")); });
    if (rows.length > 1) {
      if (!x) {
        x = document.createElement("button");
        x.type = "submit"; x.className = "del setdel"; x.name = "op"; x.value = `unset:${id}`; x.formNoValidate = true; x.textContent = "✕";
      }
      x.setAttribute("aria-label", "Remove the last set");
      rows[rows.length - 1].lastElementChild.replaceWith(x);
    }
    sets.closest("fieldset").querySelector(`input[name="n_${id}"]`).value = rows.length;
  };
  document.addEventListener("click", (ev) => {
    const x = ev.target.closest(".setdel");
    const add = ev.target.closest(".addset");
    if (!x && !add) return;
    const sets = (x || add).closest("fieldset").querySelector("[data-sets]");
    const rows = sets.querySelectorAll(".setrow");
    ev.preventDefault();
    if (x) {
      if (rows.length > 1) rows[rows.length - 1].remove();
    } else if (rows.length < 12) {
      const last = rows[rows.length - 1], row = last.cloneNode(true), n = rows.length + 1, id = sets.dataset.sets;
      row.querySelector(".sn").textContent = n;
      const [w, r] = row.querySelectorAll("input"), [lw, lr] = last.querySelectorAll("input");
      w.name = `w_${id}_${n}`; r.name = `r_${id}_${n}`; w.value = lw.value; r.value = lr.value;
      w.setAttribute("aria-label", w.getAttribute("aria-label").replace(/set \d+/, `set ${n}`));
      r.setAttribute("aria-label", r.getAttribute("aria-label").replace(/set \d+/, `set ${n}`));
      last.after(row);
    }
    fixSets(sets);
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

  // Progress chart: hover (or tap) near a day shows its values and marks its points.
  document.querySelectorAll(".chartbox").forEach((box) => {
    const svg = box.querySelector("svg.chart"), tip = box.querySelector(".ctip");
    if (!svg || !tip) return;
    const marks = [...svg.querySelectorAll(".mark[data-x]")], guide = svg.querySelector(".guide");
    const xs = [...new Set(marks.map((m) => +m.dataset.x))];
    const hide = () => { tip.hidden = true; svg.classList.remove("hot"); marks.forEach((m) => m.classList.remove("hot")); };
    const show = (ev) => {
      const ctm = svg.getScreenCTM();
      if (!ctm || !xs.length) return;
      const px = (ev.clientX - ctm.e) / ctm.a;
      const x = xs.reduce((a, b) => (Math.abs(b - px) < Math.abs(a - px) ? b : a));
      const on = marks.filter((m) => +m.dataset.x === x);
      marks.forEach((m) => m.classList.toggle("hot", on.includes(m)));
      guide.setAttribute("x1", x); guide.setAttribute("x2", x);
      svg.classList.add("hot");
      tip.replaceChildren();
      const day = document.createElement("b");
      day.textContent = on[0].dataset.day;
      tip.append(day);
      on.forEach((m) => {
        const row = document.createElement("div"), dot = document.createElement("i");
        dot.className = m.tagName === "rect" ? "sq" : "";
        dot.style.setProperty("--c", getComputedStyle(m).fill);
        row.append(dot, `${m.dataset.name}: ${m.dataset.v}`);
        if (m.dataset.t) { const t = document.createElement("span"); t.textContent = m.dataset.t; row.append(" ", t); }
        tip.append(row);
      });
      tip.hidden = false;
      // Beside the point, flipped to the other side near the right edge.
      const left = x * ctm.a + ctm.e - box.getBoundingClientRect().left;
      const w = tip.offsetWidth;
      tip.style.left = `${left + 12 + w > box.clientWidth ? Math.max(0, left - 12 - w) : left + 12}px`;
      // Above or below the day's points, so the tip never covers them.
      const ys = on.map((m) => m.getBoundingClientRect()), top = box.getBoundingClientRect().top;
      const hi = Math.min(...ys.map((r) => r.top)) - top, lo = Math.max(...ys.map((r) => r.bottom)) - top;
      const h = tip.offsetHeight;
      tip.style.top = `${hi - 10 - h >= 0 ? hi - 10 - h : Math.min(box.clientHeight - h, lo + 10)}px`;
    };
    svg.addEventListener("pointermove", show);
    svg.addEventListener("pointerdown", show);
    svg.addEventListener("pointerleave", (ev) => { if (ev.pointerType === "mouse") hide(); });
    document.addEventListener("pointerdown", (ev) => { if (!box.contains(ev.target)) hide(); });
  });

  if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js").catch(() => {});
})();
