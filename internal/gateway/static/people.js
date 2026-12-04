// The People page's copy buttons. They're hidden until this runs, so a
// browser without script, or without clipboard access, shows only the
// read-only fields, which can be selected and copied by hand.
(function () {
  "use strict";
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
  // Selecting the whole link or message on focus saves fiddling with a
  // selection on a phone.
  document.querySelectorAll(".copyable").forEach(function (f) {
    f.addEventListener("focus", function () { f.select(); });
  });
})();
