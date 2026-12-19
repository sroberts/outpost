// The browser's half of security keys: answering the sign-in page's
// challenge, and adding a key on the account page. Both forms say what to do
// when there's no script or no WebAuthn, so this only adds the ceremony.
(function () {
  "use strict";

  function supported() {
    return !!(window.PublicKeyCredential && navigator.credentials &&
      navigator.credentials.create && navigator.credentials.get);
  }

  // WebAuthn speaks ArrayBuffers; the server speaks base64url.
  function fromB64(s) {
    s = s.replace(/-/g, "+").replace(/_/g, "/");
    while (s.length % 4) s += "=";
    var bin = atob(s), out = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out.buffer;
  }
  function toB64(buf) {
    if (!buf) return null;
    var bytes = new Uint8Array(buf), bin = "";
    for (var i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
    return btoa(bin).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }
  function ids(list) {
    return (list || []).map(function (c) {
      var d = { type: c.type, id: fromB64(c.id) };
      if (c.transports) d.transports = c.transports;
      return d;
    });
  }
  function extensions(cred) {
    try { return cred.getClientExtensionResults() || {}; } catch (e) { return {}; }
  }

  function show(form, msg) {
    var p = form.parentNode.querySelector("[data-key-status]");
    if (!p) return;
    p.textContent = msg;
    p.hidden = !msg;
    // A field the server marked wrong is being tried again.
    var cur = form.querySelector('input[name="current"]');
    if (cur && !msg) {
      cur.removeAttribute("aria-invalid");
      cur.removeAttribute("aria-describedby");
    }
  }
  // What the server refused is the password or the name; either way the
  // password is asked again, so that's the field marked and focused.
  function refused(form, msg) {
    show(form, msg);
    var cur = form.querySelector('input[name="current"]');
    var p = form.parentNode.querySelector("[data-key-status]");
    if (!cur) return;
    cur.setAttribute("aria-invalid", "true");
    if (p && p.id) cur.setAttribute("aria-describedby", p.id);
    cur.focus();
  }
  // While the browser waits on the key, say so in a polite live region.
  // Cleared once the key answers or the wait ends.
  function waiting(form, on) {
    var p = form.parentNode.querySelector("[data-key-wait]");
    if (p) p.textContent = on ? "Waiting for your key\u2026" : "";
  }
  function unsupported(form) {
    var p = form.parentNode.querySelector('[data-show="unsupported"]');
    if (p) p.hidden = false;
    var b = form.querySelector("button[type=submit]");
    if (b) b.disabled = true;
  }

  function words(err, adding) {
    switch (err && err.name) {
      case "NotAllowedError":
        return adding ?
          "The key didn't answer, or adding it was cancelled. Try again, and touch the key when it blinks." :
          "Your key didn't answer in time, or the request was cancelled. Choose Use security key to try again.";
      case "InvalidStateError":
        return adding ? "That key is already added to your account." :
          "That key isn't one added to this account. Try another, or use a recovery code.";
      case "SecurityError":
        return "This browser won't use a security key at this address. Open Outpost at its usual address and try again.";
      case "AbortError":
        return "That was cancelled. Try again.";
    }
    return "Something went wrong talking to the key. Try again.";
  }

  // Sign-in: answer the challenge the page carries.
  var get = document.querySelector('form[data-keys="get"]');
  if (get) {
    var busy = false, loaded = Date.now();
    var ask = function (auto) {
      if (busy) return;
      var opts = JSON.parse(get.getAttribute("data-options")).publicKey;
      // The challenge lasts as long as the browser is told to wait. Past
      // that the server would refuse any answer, so fetch a fresh one: a
      // GET, not a reload, since this page may be the answer to a POST.
      if (Date.now() - loaded > (opts.timeout || 120000)) {
        window.location.assign(get.getAttribute("action"));
        return;
      }
      busy = true;
      show(get, "");
      opts.challenge = fromB64(opts.challenge);
      opts.allowCredentials = ids(opts.allowCredentials);
      waiting(get, true);
      navigator.credentials.get({ publicKey: opts }).then(function (cred) {
        waiting(get, false);
        get.querySelector('input[name="assertion"]').value = JSON.stringify({
          id: cred.id,
          rawId: toB64(cred.rawId),
          type: cred.type,
          authenticatorAttachment: cred.authenticatorAttachment || undefined,
          response: {
            clientDataJSON: toB64(cred.response.clientDataJSON),
            authenticatorData: toB64(cred.response.authenticatorData),
            signature: toB64(cred.response.signature),
            userHandle: toB64(cred.response.userHandle)
          },
          clientExtensionResults: extensions(cred)
        });
        get.submit();
      }).catch(function (err) {
        busy = false;
        waiting(get, false);
        // Asked unprompted, a browser that wants a tap first refuses, as
        // does someone closing the sheet before reading the page: neither
        // is a failure, and the focused button is there to ask again.
        if (auto === true && err && (err.name === "NotAllowedError" || err.name === "AbortError")) return;
        show(get, words(err, false));
      });
    };
    if (!supported() || !get.getAttribute("data-options")) {
      unsupported(get);
    } else {
      get.addEventListener("submit", function (e) { e.preventDefault(); ask(); });
      // Straight away, so a key that's already in only needs a touch. A
      // browser that wants a tap first says so, and the button is there.
      // Not over a recovery code form that came back open: that's the
      // way in being used.
      if (!document.querySelector("details.key-fallback[open]")) ask(true);
    }
  }

  // Account page: check the password, then have the key make a credential.
  var add = document.querySelector('form[data-keys="create"]');
  if (add) {
    if (!supported()) {
      unsupported(add);
    } else {
      add.addEventListener("submit", function (e) {
        e.preventDefault();
        var button = add.querySelector("button[type=submit]");
        button.disabled = true;
        show(add, "");
        var body = new URLSearchParams();
        body.set("name", add.querySelector('input[name="name"]').value);
        body.set("current", add.querySelector('input[name="current"]').value);
        fetch(add.getAttribute("data-begin"), {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "application/x-www-form-urlencoded" },
          body: body.toString()
        }).then(function (resp) {
          return resp.json().then(function (j) {
            if (!resp.ok) throw { told: j.error || "Something went wrong. Try again." };
            return j;
          });
        }).then(function (j) {
          var opts = j.publicKey;
          opts.challenge = fromB64(opts.challenge);
          opts.user.id = fromB64(opts.user.id);
          opts.excludeCredentials = ids(opts.excludeCredentials);
          waiting(add, true);
          return navigator.credentials.create({ publicKey: opts });
        }).then(function (cred) {
          waiting(add, false);
          var r = cred.response;
          add.querySelector('input[name="credential"]').value = JSON.stringify({
            id: cred.id,
            rawId: toB64(cred.rawId),
            type: cred.type,
            authenticatorAttachment: cred.authenticatorAttachment || undefined,
            response: {
              clientDataJSON: toB64(r.clientDataJSON),
              attestationObject: toB64(r.attestationObject),
              transports: r.getTransports ? r.getTransports() : []
            },
            clientExtensionResults: extensions(cred)
          });
          // Checked already; it needn't travel twice.
          add.querySelector('input[name="current"]').value = "";
          add.submit();
        }).catch(function (err) {
          button.disabled = false;
          waiting(add, false);
          if (err && err.told) refused(add, err.told);
          else show(add, words(err, true));
        });
      });
    }
  }

  // Recovery codes: copy them all, one a line, or print them. The codes
  // read and select the same without script; these only save the typing.
  var actions = document.querySelector("[data-codes-actions]");
  if (actions) {
    var copy = actions.querySelector("[data-copy-codes]");
    var said = actions.querySelector("[data-copied]");
    var print = actions.querySelector("[data-print-codes]");
    if (navigator.clipboard && navigator.clipboard.writeText) {
      copy.hidden = false;
      copy.addEventListener("click", function () {
        var codes = [];
        var items = document.querySelectorAll(".codes code");
        for (var i = 0; i < items.length; i++) codes.push(items[i].textContent);
        // Emptied first, so copying twice is announced twice.
        said.textContent = "";
        navigator.clipboard.writeText(codes.join("\n") + "\n").then(function () {
          said.textContent = "Copied";
        }, function () {
          said.textContent = "Couldn't copy. Select the codes and copy them instead.";
        });
      });
    }
    if (typeof window.print === "function") {
      print.addEventListener("click", function () { window.print(); });
    } else {
      print.hidden = true;
    }
    actions.hidden = false;
  }

  // A new access token, or an assistant's setup with one in it: copy it.
  // Each reads and selects the same without script; this only saves the
  // selecting.
  var copyBlocks = document.querySelectorAll("[data-copy-actions]");
  if (navigator.clipboard && navigator.clipboard.writeText) {
    Array.prototype.forEach.call(copyBlocks, function (copyActions) {
      var button = copyActions.querySelector("[data-copy]");
      var copied = copyActions.querySelector("[data-copied]");
      var source = document.getElementById(button.getAttribute("data-copy"));
      var what = source.id === "token-secret" ? "the token" : "it";
      button.addEventListener("click", function () {
        copied.textContent = "";
        navigator.clipboard.writeText(source.textContent).then(function () {
          copied.textContent = "Copied";
        }, function () {
          copied.textContent = "Couldn't copy. Select " + what + " and copy it instead.";
        });
      });
      copyActions.hidden = false;
    });
  }

  // Revoking access tokens: say how many are picked, and don't offer to
  // revoke none. The server checks again either way.
  var revoke = document.getElementById("tokens-revoke");
  var count = document.querySelector("[data-pick-count]");
  if (revoke && count) {
    var go = document.querySelector('button[form="tokens-revoke"]');
    var tally = function () {
      var n = document.querySelectorAll('input.pick[form="tokens-revoke"]:checked').length;
      count.textContent = n === 0 ? "Pick the tokens to revoke above first." :
        n === 1 ? "1 token picked." : n + " tokens picked.";
      go.disabled = n === 0;
    };
    document.addEventListener("change", function (e) {
      if (e.target.matches && e.target.matches('input.pick[form="tokens-revoke"]')) tally();
    });
    tally();
    count.hidden = false;
  }

  // Making a token: the app boxes count only under "Only these", and
  // ticking one chooses it.
  var scope = document.querySelector("[data-token-scope]");
  if (scope) {
    var all = scope.querySelector('input[name="scope"][value="all"]');
    var some = scope.querySelector('input[name="scope"][value="some"]');
    scope.addEventListener("change", function (e) {
      if (e.target.name === "app" && e.target.checked) some.checked = true;
      if (e.target === all) {
        var boxes = scope.querySelectorAll('input[name="app"]');
        for (var i = 0; i < boxes.length; i++) boxes[i].checked = false;
      }
    });
  }
})();
