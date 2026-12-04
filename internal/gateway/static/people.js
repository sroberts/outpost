// The People page's copy and send buttons, and the welcome and reset page's
// "Show password". Each is hidden until this runs, so a browser without
// script, or without the API it needs, shows only what works by hand.
(function () {
  "use strict";
  // Typing a long password twice, unseen, on a phone is where a new person
  // gets stuck; this shows both fields while it's ticked.
  document.querySelectorAll("label[data-reveal]").forEach(function (l) {
    var box = l.querySelector("input");
    var fields = l.closest("form").querySelectorAll('input[type="password"]');
    l.hidden = false;
    box.addEventListener("change", function () {
      fields.forEach(function (f) { f.type = box.checked ? "text" : "password"; });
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
  document.querySelectorAll("button[data-copy]").forEach(function (b) {
    var field = document.getElementById(b.dataset.copy);
    if (!field) return;
    var label = b.querySelector("span");
    var words = label.textContent;
    b.hidden = false;
    b.addEventListener("click", function () {
      navigator.clipboard.writeText(field.value).then(function () {
        label.textContent = "Copied";
        setTimeout(function () { label.textContent = words; }, 2000);
      }, function () {
        field.select();
      });
    });
  });
})();
