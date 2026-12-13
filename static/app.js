// Small progressive enhancement. Every page works without it except the
// one-tap recovery ticks and background saving in the routine editor.
(() => {
  // Recovery ticks: flip at once, save in the background, undo on failure.
  document.addEventListener("click", async (ev) => {
    const btn = ev.target.closest("[data-item]");
    if (!btn || btn.disabled) return;
    const on = btn.getAttribute("aria-pressed") !== "true";
    const set = (v) => {
      btn.classList.toggle("on", v);
      btn.setAttribute("aria-pressed", String(v));
    };
    set(on);
    if (navigator.vibrate) navigator.vibrate(8);
    btn.classList.add("pending");
    try {
      const body = new URLSearchParams({ date: btn.dataset.date, item: btn.dataset.item });
      const res = await fetch("/recovery", { method: "POST", body, credentials: "same-origin" });
      if (!res.ok) throw new Error(res.status);
      set((await res.json()).on);
    } catch {
      set(!on);
    } finally {
      btn.classList.remove("pending");
    }
  });

  // Confirm destructive buttons.
  document.addEventListener("click", (ev) => {
    const b = ev.target.closest("[data-confirm]");
    if (b && !window.confirm(b.dataset.confirm)) ev.preventDefault();
  });

  // Exercise picker submits on change.
  document.querySelectorAll("select[data-autosubmit]").forEach((s) =>
    s.addEventListener("change", () => s.form.submit()));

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
      // Times a week can't be lower than the number of planned days.
      if (ev.target.name === "days") {
        const per = form.querySelector("select[name=per_week]");
        const n = form.querySelectorAll("input[name=days]:checked").length;
        if (per && Number(per.value) < n) per.value = String(n);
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

  // Select the whole value when tapping a number field, so typing replaces it.
  document.addEventListener("focusin", (ev) => {
    const el = ev.target;
    if (el.matches?.(".sets input, .num")) setTimeout(() => el.select(), 0);
  });

  if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js").catch(() => {});
})();
