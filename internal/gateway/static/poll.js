// Reload the catalog while an action runs or an app is coming back, so the row
// shows when it's done. Not while a Manage menu or a confirmation is open: a
// reload would close it under the admin's thumb, nor while the filter holds
// something typed, which a reload would wipe. An open usage panel doesn't hold
// back an action, which it could leave stuck on screen, though it's opened
// again after the reload; it does hold back an app crash-looping, which is
// just when someone wants to read its graphs.
// Nor while the tab is out of view: every load renews the session, and an app
// that never comes back would keep a forgotten tab signed in.
// Only loaded while something is under way.
(function () {
  "use strict";
  var filter = document.getElementById("filter");
  // Every 3s, or slower when the page says so: an app in a crash loop.
  var me = document.currentScript;
  var every = (Number(me && me.dataset.every) || 3) * 1000;
  function tick() {
    var acting = document.querySelector(".stop.busy");
    if (document.hidden || document.querySelector(acting ? "details[open]:not(.stats)" : "details[open]") || (filter && filter.value)) {
      setTimeout(tick, every);
      return;
    }
    // The reload goes ahead under an open usage panel while an action runs,
    // so the panel is opened again on the page it brings back (menus.js).
    var open = Array.prototype.map.call(document.querySelectorAll("li[id] details.stats[open]"), function (d) {
      return d.closest("li[id]").id;
    });
    try {
      if (open.length) sessionStorage.setItem("outpost-reopen", JSON.stringify({ path: location.pathname, ids: open }));
    } catch (e) { /* storage refused: the panel closes, as it always did */ }
    location.reload();
  }
  setTimeout(tick, every);
})();
