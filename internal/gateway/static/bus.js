// Live event tailing on the /bus admin page via Server-Sent Events.
(function () {
  "use strict";
  var box = document.getElementById("bus-tail");
  var list = document.getElementById("bus-events");
  if (!box || !list || typeof EventSource === "undefined") {
    return;
  }
  box.parentElement.hidden = false;
  var source = null;

  function renderEvent(rec) {
    var empty = document.getElementById("bus-empty");
    if (empty) {
      empty.remove();
    }
    var li = document.createElement("li");
    li.className = "log-line";

    var meta = document.createElement("div");
    meta.className = "log-meta";
    var t = document.createElement("time");
    var when = (rec.event && rec.event.time) || rec.published_at || "";
    t.textContent = when ? new Date(when).toLocaleTimeString() : "";
    meta.appendChild(t);
    meta.appendChild(document.createTextNode(" "));

    var subj = document.createElement("span");
    subj.className = "log-svc";
    subj.textContent = rec.subject || "";
    meta.appendChild(subj);

    if (rec.event && rec.event.outpostuser) {
      meta.appendChild(document.createTextNode(" "));
      var user = document.createElement("span");
      user.className = "tag";
      user.textContent = rec.event.outpostuser;
      meta.appendChild(user);
    }
    li.appendChild(meta);

    var msg = document.createElement("p");
    msg.className = "log-msg";
    var typ = (rec.event && rec.event.type) || "";
    var id = (rec.event && rec.event.id) || "";
    msg.textContent = typ + (id ? " · id " + id : "");
    li.appendChild(msg);

    var fields = document.createElement("p");
    fields.className = "log-fields";
    var code = document.createElement("code");
    if (rec.event && rec.event.data !== undefined) {
      code.textContent = typeof rec.event.data === "string" ? rec.event.data : JSON.stringify(rec.event.data);
    } else {
      code.textContent = rec.raw || "{}";
    }
    fields.appendChild(code);
    li.appendChild(fields);

    list.insertBefore(li, list.firstChild);
    while (list.children.length > 200) {
      list.removeChild(list.lastChild);
    }
  }

  function start() {
    if (source) {
      return;
    }
    var url = box.getAttribute("data-tail-url") || "/.outpost/api/bus/tail";
    source = new EventSource(url);
    source.addEventListener("cloudevent", function (ev) {
      try {
        renderEvent(JSON.parse(ev.data));
      } catch (_) {}
    });
  }

  function stop() {
    if (source) {
      source.close();
      source = null;
    }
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
