// Same storage key and default (light) as ThemeToggle.tsx.
(function () {
  var stored = localStorage.getItem("ob_theme");
  document.documentElement.dataset.theme = stored === "dark" ? "dark" : "light";
})();
