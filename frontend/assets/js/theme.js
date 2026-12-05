(() => {
  const key = "np_theme";
  const system = matchMedia("(prefers-color-scheme: dark)");
  const themes = ["system", "light", "dark"];
  let preference = "system";
  try {
    const stored = localStorage.getItem(key);
    if (themes.includes(stored)) preference = stored;
  } catch { /* Theme remains available for this visit. */ }

  function apply() {
    document.documentElement.dataset.theme = preference === "system" ? (system.matches ? "dark" : "light") : preference;
  }
  apply();
  system.addEventListener("change", apply);

  window.npThemeControl = select => {
    select.value = preference;
    select.addEventListener("change", () => {
      preference = select.value;
      try { localStorage.setItem(key, preference); } catch { /* Keep the in-memory preference. */ }
      document.querySelectorAll(".theme-select").forEach(control => { control.value = preference; });
      apply();
    });
    return select;
  };
  document.addEventListener("DOMContentLoaded", () => window.npThemeControl(document.getElementById("welcomeTheme")));
})();
