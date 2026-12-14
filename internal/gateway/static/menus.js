// Plain details elements work without any of this. With it, a confirmation
// gets a real Cancel, Escape closes the innermost menu showing and hands focus
// back to what opened it, a reload lands on the note it was sent to, and a
// usage panel open when poll.js reloaded is open again.
(function () {
  "use strict";
  // Usage panels poll.js's reload closed, opened again: the page refreshed
  // its figures, and the admin was reading them. Once, on the same page.
  try {
    var reopen = JSON.parse(sessionStorage.getItem("outpost-reopen") || "null");
    sessionStorage.removeItem("outpost-reopen");
    if (reopen && reopen.path === location.pathname) {
      reopen.ids.forEach(function (id) {
        var li = document.getElementById(id);
        var d = li && li.querySelector("details.stats");
        if (d) d.open = true;
      });
    }
  } catch (e) { /* nothing kept, or storage refused: the panels stay shut */ }
  function close(d) {
    d.open = false;
    d.querySelector("summary").focus();
  }
  // One Cancel a confirmation, however many forms it holds: after the last
  // of its own forms, beside what it submits, or at its foot when its forms
  // are all folded inside a choice of their own.
  document.querySelectorAll("details.confirm").forEach(function (d) {
    var forms = Array.prototype.filter.call(d.querySelectorAll("form"), function (f) {
      return f.closest("details") === d;
    });
    // A confirm can also post a form kept outside it, as revoking the
    // access tokens picked in a list does, through a button[form].
    var outside = d.querySelector(":scope > button[form]");
    if (!forms.length && !outside && !d.querySelector("form")) return;
    var cancel = document.createElement("button");
    cancel.type = "button";
    cancel.className = "plain cancel";
    cancel.textContent = "Cancel";
    cancel.addEventListener("click", function () { close(d); });
    if (forms.length) forms[forms.length - 1].after(cancel);
    else if (outside) outside.after(cancel);
    else d.append(cancel);
  });
  document.addEventListener("keydown", function (e) {
    if (e.key !== "Escape") return;
    // A menu closed by opening another keeps its own confirmation open, unseen.
    var open = Array.prototype.filter.call(
      document.querySelectorAll("details.confirm[open], details.acts[open]"),
      function (d) { return d.offsetParent !== null; }
    );
    if (open.length) close(open[open.length - 1]);
  });
  // A link to something folded away, such as a provider's key on the AI
  // page, opens what it's folded in; not every browser does that itself.
  function reveal() {
    var t = location.hash && document.getElementById(location.hash.slice(1));
    if (!t) return null;
    var folded = false;
    for (var d = t; d; d = d.parentElement) {
      if (d.tagName === "DETAILS" && !d.open) { d.open = true; folded = true; }
    }
    if (folded) t.scrollIntoView();
    // A link straight to a form, such as a provider's key, is a link to
    // fill it in.
    var field = t.matches("details.confirm") && t.querySelector("input:not([type=hidden])");
    if (field) field.focus({ preventScroll: true });
    return t;
  }
  window.addEventListener("hashchange", reveal);
  // Following a link to the hash already in the address fires no
  // hashchange, so a form closed since would stay folded.
  document.addEventListener("click", function (e) {
    var a = e.target.closest && e.target.closest("a[href^='#']");
    if (a && a.getAttribute("href") === location.hash) reveal();
  });
  // A password asked for only to change an email shows once the email
  // typed differs from the one saved, and stays when it's the field at
  // fault. Without this script it's always there.
  var asked = document.querySelectorAll("[data-recheck-for]");
  var at = asked.length && document.getElementById(asked[0].getAttribute("data-recheck-for"));
  var faulted = Array.prototype.some.call(asked, function (el) { return el.hasAttribute("aria-invalid"); });
  if (at && !faulted) {
    var norm = function (s) { return (s || "").trim().toLowerCase(); };
    var saved = norm(at.getAttribute("data-saved"));
    var sync = function () {
      var same = norm(at.value) === saved;
      asked.forEach(function (el) { el.hidden = same; });
    };
    at.addEventListener("input", sync);
    sync();
  }
  var target = reveal();
  if (target && target.hasAttribute("tabindex")) target.focus({ preventScroll: true });
  // A refused setting comes back in place, with no hash to land on, so its
  // error takes focus the way a saved one's note does.
  var refusal = !target && document.querySelector(".app-set .error[tabindex]");
  if (refusal) refusal.focus();
})();
