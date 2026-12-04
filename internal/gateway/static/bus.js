// Live event tailing on the /bus admin page via Server-Sent Events. Rows are
// built with textContent only: event data is whatever an app sent.
(function () {
  "use strict";
  var box = document.getElementById("bus-tail");
  var list = document.getElementById("bus-events");
  var count = document.getElementById("bus-count");
  if (!box || !list || typeof EventSource === "undefined") {
    return;
  }
  box.parentElement.hidden = false;
  var source = null;
  var fresh = 0;
  var SHORT = 240; // matches busDataShort on the server

  function say(text) {
    if (count) {
      count.textContent = text;
    }
  }

  function pad(n) {
    return (n < 10 ? "0" : "") + n;
  }

  // The server's own format, so tailed rows read like the ones it drew.
  function stamp(d) {
    return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate()) +
      " " + pad(d.getHours()) + ":" + pad(d.getMinutes()) + ":" + pad(d.getSeconds());
  }

  function el(tag, cls, text) {
    var n = document.createElement(tag);
    if (cls) {
      n.className = cls;
    }
    if (text !== undefined) {
      n.textContent = text;
    }
    return n;
  }

  // The tail streams by subject alone; the page's other filters are applied
  // here the way the server applies them to a search, so the list never
  // gains rows its own filters would leave out.
  var want = {
    user: box.getAttribute("data-user") || "",
    type: box.getAttribute("data-type") || "",
    q: (box.getAttribute("data-q") || "").trim().toLowerCase()
  };

  function matches(rec) {
    var ev = rec.event || {};
    if (want.user && ev.outpostuser !== want.user) {
      return false;
    }
    if (want.type && ev.type !== want.type) {
      return false;
    }
    if (want.q) {
      var hay = ((rec.subject || "") + " " + JSON.stringify(ev) + " " + (rec.raw || "")).toLowerCase();
      if (hay.indexOf(want.q) < 0) {
        return false;
      }
    }
    return true;
  }

  function renderEvent(rec) {
    if (!matches(rec)) {
      return;
    }
    var empty = document.getElementById("bus-empty");
    if (empty) {
      empty.remove();
    }
    var ev = rec.event || {};
    var li = el("li", "log-line");

    var meta = el("div", "log-meta");
    // A replay keeps its original's time; it's timed by when it went back
    // on the bus, as the server's rows are, and says when it was first sent.
    var replayed = !!rec.replayed_from;
    var when = (replayed && rec.published_at) || ev.time || rec.published_at || "";
    var t = el("time");
    if (when) {
      var d = new Date(when);
      if (!isNaN(d)) {
        t.dateTime = d.toISOString();
        t.textContent = stamp(d);
      }
    }
    var sent = "";
    if (replayed) {
      var s0 = new Date(ev.time || rec.published_at || "");
      sent = isNaN(s0) ? "" : stamp(s0);
      if (sent) {
        t.title = "First sent " + sent;
      }
    }
    meta.appendChild(t);
    var subj = el("span", "log-svc", rec.subject || "");
    subj.title = rec.subject || "";
    meta.appendChild(subj);
    li.appendChild(meta);

    // The same order as the server's rows: the payload is the message, and
    // what it is, who it's for and its place in the stream go beneath.
    var data;
    if (ev.data !== undefined) {
      data = typeof ev.data === "string" ? ev.data : JSON.stringify(ev.data);
    } else {
      data = rec.raw || "{}";
    }
    var chars = Array.from(data);
    if (chars.length > SHORT) {
      var fold = el("details", "log-msg bus-data");
      var sum = el("summary");
      sum.appendChild(el("span", "bus-preview", chars.slice(0, SHORT).join("") + "…"));
      sum.appendChild(el("span", "bus-less", "Less"));
      fold.appendChild(sum);
      fold.appendChild(document.createTextNode(data));
      li.appendChild(fold);
    } else {
      li.appendChild(el("p", "log-msg", data));
    }

    var parts = [];
    if (sent) {
      parts.push("Replayed, first sent " + sent);
    }
    if (ev.type && ev.type !== (rec.subject || "") + ".v1") {
      parts.push(ev.type);
    }
    if (ev.outpostuser) {
      parts.push("for " + ev.outpostuser);
    }
    if (rec.sequence) {
      parts.push("#" + rec.sequence);
    }
    if (ev.id) {
      parts.push("event " + Array.from(ev.id).slice(0, 8).join(""));
    }
    if (parts.length) {
      li.appendChild(el("p", "log-fields", parts.join(" · ")));
    }

    list.insertBefore(li, list.firstChild);
    while (list.children.length > 200) {
      list.removeChild(list.lastChild);
    }
    fresh++;
    announce();
  }

  // A busy bus would have a screen reader read out every event; the count
  // is announced at most every few seconds instead.
  var pending = null;
  function announce() {
    if (pending) {
      return;
    }
    pending = setTimeout(function () {
      pending = null;
      if (source) {
        say(fresh + (fresh === 1 ? " new event" : " new events") + " since you started watching");
      }
    }, 3000);
  }

  function start() {
    if (source) {
      return;
    }
    var url = box.getAttribute("data-tail-url") || "/.outpost/api/bus/tail";
    fresh = 0;
    say("Watching for new events…");
    source = new EventSource(url);
    source.addEventListener("cloudevent", function (e) {
      try {
        renderEvent(JSON.parse(e.data));
      } catch (_) {
        // A frame that isn't an event record is skipped; the next one may be fine.
      }
    });
    source.onopen = function () {
      if (!fresh) {
        say("Watching for new events…");
      }
    };
    source.onerror = function () {
      // EventSource reconnects by itself unless the server refused outright.
      say(source && source.readyState === EventSource.CLOSED
        ? "Stopped: the bus refused the connection. Reload to try again."
        : "Lost the connection; reconnecting…");
    };
  }

  function stop() {
    if (pending) {
      clearTimeout(pending);
      pending = null;
    }
    if (source) {
      source.close();
      source = null;
    }
    say(fresh ? fresh + (fresh === 1 ? " new event" : " new events") + " while watching" : "");
  }

  box.addEventListener("change", function () {
    if (box.checked) {
      start();
    } else {
      stop();
    }
  });
  if (box.checked) {
    start();
  }
})();
