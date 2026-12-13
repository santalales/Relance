// Tiny progressive enhancement: everything works without it except the toggles.
(() => {
  // Recovery ticks: flip at once, save in the background, undo on failure.
  document.addEventListener("click", async (ev) => {
    const btn = ev.target.closest("[data-habit]");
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
      const body = new URLSearchParams({ date: btn.dataset.date, habit: btn.dataset.habit });
      const res = await fetch("/habit", { method: "POST", body, credentials: "same-origin" });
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

  // Select the whole value when tapping a number field, so typing replaces it.
  document.addEventListener("focusin", (ev) => {
    const el = ev.target;
    if (el.matches?.(".sets input")) setTimeout(() => el.select(), 0);
  });

  if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js").catch(() => {});
})();
