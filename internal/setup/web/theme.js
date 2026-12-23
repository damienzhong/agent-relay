"use strict";
// 外观: 跟随系统 (no data-theme), or fixed 浅色 / 深色. The setting lives in
// the background (Settings.Appearance); this copy in localStorage only
// paints the first frame in the right colors. In the App window it also
// tells AgentRelay.app, which sets the window's appearance to match.
(function () {
  const root = document.documentElement;
  function paint(pref) {
    if (pref === "light" || pref === "dark") root.dataset.theme = pref;
    else delete root.dataset.theme;
  }
  function apply(pref) {
    pref = pref === "light" || pref === "dark" ? pref : "system";
    paint(pref);
    try { localStorage.setItem("ar-theme", pref); } catch (e) { /* private window */ }
    try { window.webkit.messageHandlers.agentrelay.postMessage({ op: "theme", value: pref }); } catch (e) { /* a browser */ }
  }
  try { paint(localStorage.getItem("ar-theme")); } catch (e) { /* private window */ }
  window.ARTheme = { apply, set: apply };
})();
