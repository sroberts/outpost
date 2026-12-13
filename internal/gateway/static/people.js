// The People page's copy and send buttons, the welcome and reset page's
// "Show password", and the check that a password was typed the same twice.
// The buttons are hidden until this runs, so a browser without script, or
// without the API it needs, shows only what works by hand.
(function () {
  "use strict";
  // A link just made is the answer to a post, so a reload would post again,
  // making a new link and ending this one. The server holds it for a few
  // minutes under a URL of its own; with that in the address bar, a reload
  // fetches the same link instead.
  var held = document.querySelector("[data-held]");
  if (held && window.history && history.replaceState) {
    history.replaceState(null, "", held.dataset.held);
  }
  // Typing a long password twice, unseen, on a phone is where a new person
  // gets stuck; this shows both fields while it's ticked.
  document.querySelectorAll("label[data-reveal]").forEach(function (l) {
    var box = l.querySelector("input");
    var form = l.closest("form");
    var fields = form.querySelectorAll('input[type="password"]');
    var show = function (on) {
      fields.forEach(function (f) { f.type = on ? "text" : "password"; });
    };
    l.hidden = false;
    box.addEventListener("change", function () { show(box.checked); });
    // Submitted as text, the password would be filed in the browser's
    // ordinary form history, offered back in plain sight, and a password
    // manager wouldn't recognise it to save. It leaves as a password.
    form.addEventListener("submit", function () {
      box.checked = false;
      show(false);
    });
  });
  // A mismatch is caught here, before the trip to the server and back
  // empties both fields; the server still checks.
  document.querySelectorAll("input[data-match]").forEach(function (c) {
    var first = c.form.elements[c.dataset.match];
    if (!first) return;
    // Said in words beside the field as well as in red, once there's a
    // mismatch to say, and linked so a screen reader hears why.
    var said = document.getElementById(c.id + "-error");
    var mark = function (on) {
      if (on) c.setAttribute("aria-invalid", "true");
      else c.removeAttribute("aria-invalid");
      if (!said) return;
      said.hidden = !on;
      if (on) c.setAttribute("aria-describedby", said.id);
      else c.removeAttribute("aria-describedby");
    };
    var check = function () {
      c.setCustomValidity(c.value && c.value !== first.value ? "The two passwords don't match." : "");
      if (!c.validationMessage) mark(false);
    };
    c.addEventListener("input", check);
    first.addEventListener("input", check);
    // Marked once they've left the field, not at the first keystroke, so a
    // half-typed confirmation doesn't go red.
    c.addEventListener("blur", function () {
      mark(!!(c.validationMessage && c.value));
    });
  });
  // The phone's share sheet sends the message straight to Messages or a
  // chat, where copying means switching apps and pasting.
  if (navigator.share) {
    document.querySelectorAll("button[data-share]").forEach(function (b) {
      var field = document.getElementById(b.dataset.share);
      if (!field) return;
      b.hidden = false;
      b.addEventListener("click", function () {
        // A dismissed share sheet rejects; there's nothing to do about it.
        navigator.share({ text: field.value }).catch(function () {});
      });
    });
  }
  document.querySelectorAll(".copyable").forEach(function (f) {
    f.addEventListener("focus", function () { f.select(); });
  });
  if (!navigator.clipboard) return;
  // The pill's own words change, which a screen reader doesn't announce;
  // the status line beside them says it once.
  var said = document.querySelector("[data-copied]");
  document.querySelectorAll("button[data-copy]").forEach(function (b) {
    var field = document.getElementById(b.dataset.copy);
    if (!field) return;
    var label = b.querySelector("span");
    var words = label.textContent;
    b.hidden = false;
    b.addEventListener("click", function () {
      navigator.clipboard.writeText(field.value).then(function () {
        label.textContent = "Copied";
        if (said) said.textContent = "Copied";
        setTimeout(function () {
          label.textContent = words;
          if (said) said.textContent = "";
        }, 2000);
      }, function () {
        field.select();
      });
    });
  });
})();
