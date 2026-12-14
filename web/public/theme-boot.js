// Applies a stored theme choice before the first paint. Loaded as a classic
// external script so that it blocks rendering and passes script-src 'self'.
(function () {
  try {
    var v = window.localStorage.getItem("kura.theme");
    if (v === "dark" || v === "light") document.documentElement.setAttribute("data-theme", v);
  } catch (e) {
    // Storage is unavailable: follow the system setting.
  }
})();
