/* HoldBack — the local interface.
 *
 * Every rule and every sum lives in the Go package behind /api. This page
 * sends what was typed, as typed, and draws the answers; it parses no amount
 * and works out no due date, so there is no second copy of the arithmetic to
 * drift from the tested one. It formats minor units for display only.
 *
 * Everything is built with createElement and textContent: a bill number, a
 * bank name or a note goes into the page as text, never as markup. */
(function () {
  "use strict";

  /* ---------- helpers ---------- */

  function el(tag, className, text) {
    var node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  }
  function clear(node) { while (node.firstChild) node.removeChild(node.firstChild); }
  function byId(id) { return document.getElementById(id); }
  function val(id) { return byId(id).value; }
  function setVal(id, v) { byId(id).value = v === undefined || v === null ? "" : v; }

  function flash(message, level) {
    var box = byId("flash");
    box.textContent = message || "";
    if (level) box.setAttribute("data-level", level); else box.removeAttribute("data-level");
    box.hidden = !message;
    if (message) box.scrollIntoView({ block: "nearest" });
  }
  function fail(err) { flash(err && err.message ? err.message : String(err), "bad"); }

  function api(method, path, body) {
    var options = { method: method, headers: {} };
    if (body !== undefined) {
      options.headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(body);
    }
    return fetch(path, options).then(function (response) {
      return response.json().then(function (payload) {
        if (!response.ok) throw new Error((payload && payload.error) || ("the tool returned " + response.status));
        return payload;
      }, function () { throw new Error("the tool returned " + response.status + " with an unreadable answer"); });
    });
  }

  function q(params) {
    var parts = [];
    Object.keys(params).forEach(function (k) {
      if (params[k] !== undefined && params[k] !== null && params[k] !== "") parts.push(encodeURIComponent(k) + "=" + encodeURIComponent(params[k]));
    });
    return parts.length ? "?" + parts.join("&") : "";
  }

  var SYMBOL = { INR: "₹", PHP: "₱" };
  var LOCALE = { INR: "en-IN", PHP: "en-PH" };
  // Display only: minor units in, grouped text out. Amounts stay far below 2^53.
  function money(minor, cur) {
    var neg = minor < 0; if (neg) minor = -minor;
    var whole = Math.floor(minor / 100), paise = minor % 100;
    var text = (SYMBOL[cur] || cur + " ") + new Intl.NumberFormat(LOCALE[cur] || "en-IN").format(whole) + "." + (paise < 10 ? "0" : "") + paise;
    return (neg ? "-" : "") + text;
  }
  // For putting a stored amount back into an input when correcting it.
  function plain(minor) { var p = minor % 100; return Math.floor(minor / 100) + "." + (p < 10 ? "0" : "") + p; }
  function pct(bp) { var s = (bp / 100).toFixed(2).replace(/\.?0+$/, ""); return s + "%"; }
  function dateText(d) { return d ? d : "not recorded"; }
  function localTime(iso) {
    var d = new Date(iso);
    return isNaN(d) ? iso : d.toLocaleString(undefined, { year: "numeric", month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
  }

  var KIND = { terms: "Terms", bill: "Bill", release: "Release", completion: "Completion", dlp_end: "DLP end stated",
    bg: "Guarantee", bg_extend: "Guarantee extended", bg_close: "Guarantee closed", withdraw: "Withdrawal" };
  var STATUS = { undated: "Cannot be dated", not_due: "Not yet due", due: "Due now", overdue: "Overdue", settled: "Released", nothing: "Nothing held" };
  var STATUS_TONE = { undated: "amber", not_due: "grey", due: "amber", overdue: "red", settled: "green", nothing: "grey" };
  var LEVEL_TONE = { bad: "red", warn: "amber", info: "grey", ok: "green" };
  var TRIGGER = { completion: "On completion", dlp_end: "At the end of the DLP", date: "On a fixed date" };

  /* ---------- state ---------- */

  var state = null;
  var current = null;      // the last /api/project payload for the selected project
  var correcting = null;   // {kind, seq} while a correction is being typed
  var bgCorrecting = null; // seq of the guarantee entry being corrected

  function asOf() { return val("asof"); }
  function projectById(id) {
    for (var i = 0; state && i < state.projects.length; i++) if (state.projects[i].id === id) return state.projects[i];
    return null;
  }

  /* ---------- tabs ---------- */

  var tabs = Array.prototype.slice.call(document.querySelectorAll("[data-tab]"));
  var showing = "chase";
  function show(name) {
    showing = name;
    tabs.forEach(function (b) {
      var on = b.getAttribute("data-tab") === name;
      b.setAttribute("aria-pressed", on ? "true" : "false");
      byId("panel-" + b.getAttribute("data-tab")).hidden = !on;
    });
    flash("");
    refresh();
  }
  tabs.forEach(function (b) { b.addEventListener("click", function () { show(b.getAttribute("data-tab")); }); });

  function refresh() {
    if (showing === "chase") return drawChase();
    if (showing === "project") return loadProject();
    if (showing === "record") return drawRecordHints();
    if (showing === "bg") return drawGuarantees();
    if (showing === "statement") return drawStatement();
  }
  byId("asof").addEventListener("change", refresh);
  // A page left open overnight takes "today" again when it comes back.
  window.addEventListener("focus", function () { loadState().then(refresh, fail); });

  /* ---------- state and project pickers ---------- */

  function loadState() {
    return api("GET", "/api/state").then(function (s) {
      state = s;
      byId("asof").min = s.today; // the server refuses a past date: entries are not filtered by date
      byId("data-file").textContent = s.dataFile;
      byId("data-file-full").textContent = s.dataFile;
      setVal("set-name", s.contractor.name);
      setVal("set-address", s.contractor.address);
      setVal("set-days", s.alertDays);
      fillPickers();
      var purpose = byId("bg-purpose");
      if (!purpose.options.length) s.purposes.forEach(function (p) { var o = el("option", null, p.label); o.value = p.value; purpose.appendChild(o); });
    });
  }

  function fillPickers() {
    Array.prototype.forEach.call(document.querySelectorAll(".project-select"), function (sel) {
      var keep = sel.value;
      clear(sel);
      var blank = el("option", null, state.projects.length ? "Choose a project" : "No projects yet: create one under New project");
      blank.value = "";
      sel.appendChild(blank);
      state.projects.forEach(function (p) {
        var o = el("option", null, p.name + " · " + p.client + " (" + p.currency + ")");
        o.value = p.id;
        sel.appendChild(o);
      });
      if (projectById(keep)) sel.value = keep;
      else if (state.projects.length === 1) sel.value = state.projects[0].id;
    });
  }
  function pick(id) {
    Array.prototype.forEach.call(document.querySelectorAll(".project-select"), function (sel) { sel.value = id; });
  }

  /* ---------- the chase list ---------- */

  function countCard(label, value, tone) {
    var c = el("div", "c" + (tone ? " " + tone : ""));
    c.appendChild(el("div", "n", value));
    c.appendChild(el("div", "l", label));
    return c;
  }

  function drawChase() {
    return api("GET", "/api/chase" + q({ asOf: asOf() })).then(function (ch) {
      var totals = byId("chase-totals"), items = byId("chase-items");
      clear(totals); clear(items);
      if (!ch.projects) {
        items.appendChild(el("p", "empty", "No projects recorded yet. An empty list means nothing has been entered, not that nothing is owed to you. Start under New project."));
        return;
      }
      totals.appendChild(el("p", "k2", "As of " + ch.asOf + " · looking " + ch.alertDays + " days ahead"));
      ch.totals.forEach(function (t) {
        var row = el("div", "counts");
        row.appendChild(countCard("Claim now (" + t.currency + ")", money(t.claimableNow, t.currency), t.claimableNow ? "amber" : ""));
        row.appendChild(countCard("of which overdue", money(t.overdue, t.currency), t.overdue ? "red" : ""));
        row.appendChild(countCard("Held, not yet due", money(t.notYetDue, t.currency), ""));
        row.appendChild(countCard("Held, cannot be dated", money(t.undated, t.currency), t.undated ? "amber" : ""));
        row.appendChild(countCard("Total held · " + t.projects + " project" + (t.projects === 1 ? "" : "s"), money(t.held, t.currency), ""));
        row.appendChild(countCard("Guarantees open · " + t.bgOpenCount, money(t.bgOpen, t.currency), ""));
        totals.appendChild(row);
      });
      if (!ch.items.length) {
        items.appendChild(el("p", "empty", "Nothing due, overdue, undated or expiring within " + ch.alertDays + " days, on what is recorded. Check that every bill and guarantee is entered."));
        return;
      }
      var list = el("ul", "reasons");
      ch.items.forEach(function (it) {
        var li = el("li", "lv-" + it.level);
        var head = el("div", "head2");
        head.appendChild(el("span", "chip " + LEVEL_TONE[it.level], it.level === "bad" ? "act now" : it.level === "warn" ? "attention" : "coming up"));
        head.appendChild(el("span", "what", it.what));
        if (it.amount) head.appendChild(el("span", "amt", money(it.amount, it.currency)));
        li.appendChild(head);
        li.appendChild(el("span", "where", it.projectName + " · " + it.client));
        li.appendChild(el("span", "why2", it.text));
        list.appendChild(li);
      });
      items.appendChild(list);
    }, fail);
  }

  /* ---------- a stacked table: real table on a wide screen, labelled rows on a phone ---------- */

  function table(cols, rows, extraClass) {
    var wrap = el("div", "tablewrap");
    wrap.tabIndex = 0;
    var t = el("table", "breakdown stack" + (extraClass ? " " + extraClass : ""));
    var thead = el("thead"), tr = el("tr");
    cols.forEach(function (c) { tr.appendChild(el("th", c.num ? "num" : null, c.label)); });
    thead.appendChild(tr); t.appendChild(thead);
    var tb = el("tbody");
    rows.forEach(function (r) {
      var row = el("tr", r._class || null);
      cols.forEach(function (c, i) {
        var td = el("td", c.num ? "num" : null);
        td.setAttribute("data-label", c.label);
        var v = r[i];
        if (v instanceof Node) td.appendChild(v); else td.textContent = v === undefined || v === null ? "" : String(v);
        row.appendChild(td);
      });
      tb.appendChild(row);
    });
    t.appendChild(tb);
    wrap.appendChild(t);
    return wrap;
  }

  function flagsNode(flags) {
    if (!flags || !flags.length) return el("span", "okmark", "matches the terms");
    var ul = el("ul", "flags");
    flags.forEach(function (f) { ul.appendChild(el("li", null, f)); });
    return ul;
  }

  /* ---------- the project ledger ---------- */

  byId("project-pick").addEventListener("change", function () { pick(val("project-pick")); loadProject(); });

  function loadProject() {
    var id = val("project-pick"), body = byId("project-body");
    if (!id) { clear(body); current = null; body.appendChild(el("p", "empty", state && state.projects.length ? "Choose a project." : "No projects yet. Create one under New project.")); return Promise.resolve(); }
    return api("GET", "/api/project" + q({ id: id, asOf: asOf() })).then(function (data) { current = data; drawProject(data); }, fail);
  }

  function drawProject(data) {
    var body = byId("project-body"), p = data.position, cur = p.project.currency;
    clear(body);
    var head = el("p", "k2", p.project.client + (p.project.contractRef ? " · " + p.project.contractRef : "") + " · amounts in " + cur + " · as of " + p.asOf);
    body.appendChild(head);
    p.warnings.forEach(function (w) { body.appendChild(el("p", "cycle-warn", w)); });

    var counts = el("div", "counts");
    counts.appendChild(countCard("Deducted", money(p.deducted, cur)));
    counts.appendChild(countCard("Released", money(p.released, cur)));
    counts.appendChild(countCard("Held", money(p.held, cur), p.held < 0 ? "red" : ""));
    counts.appendChild(countCard("Claim now", money(p.claimableNow, cur), p.claimableNow ? "amber" : ""));
    counts.appendChild(countCard("Overdue", money(p.overdue, cur), p.overdue ? "red" : ""));
    counts.appendChild(countCard("Cannot be dated", money(p.undated, cur), p.undated ? "amber" : ""));
    body.appendChild(counts);

    var dl = el("dl", "facts");
    function fact(k, v) { var d = el("div"); d.appendChild(el("dt", null, k)); d.appendChild(el("dd", null, v)); dl.appendChild(d); }
    var t = p.terms;
    fact("Retention", pct(t.rateBP) + " of each bill's work value" + (t.capBP ? ", capped at " + pct(t.capBP) + " of " + money(t.contractValue, cur) + " = " + money(p.capAmount, cur) : ", no cap recorded"));
    fact("Completion", dateText(p.completion));
    fact("DLP", t.dlpMonths + " months; ends " + dateText(p.dlpEnd));
    fact("DLP end worked out as", p.dlpBasis);
    fact("Client pays within", t.payDays + " days of a release falling due");
    if (t.clauseRef) fact("Contract clause", t.clauseRef);
    body.appendChild(dl);

    body.appendChild(el("h3", "sub", "Release tranches"));
    body.appendChild(table(
      [{ label: "Tranche" }, { label: "Share" }, { label: "Falls due" }, { label: "Pay by" }, { label: "Amount", num: true }, { label: "Released", num: true }, { label: "Outstanding", num: true }, { label: "Status" }],
      p.tranches.map(function (tr) {
        var chip = el("span", "chip " + STATUS_TONE[tr.status], STATUS[tr.status] + (tr.status === "overdue" ? " " + tr.days + "d" : tr.status === "not_due" ? " in " + tr.days + "d" : ""));
        return [tr.label, pct(tr.shareBP), dateText(tr.triggerOn), dateText(tr.payBy), money(tr.amount, cur), money(tr.covered, cur), money(tr.outstanding, cur), chip];
      })));
    body.appendChild(el("p", "hint", "Releases are applied to the tranche that falls due first. A tranche's share is of all retention deducted so far, so it grows with later bills; the odd paisa or centavo of a split goes to the last tranche."));

    body.appendChild(el("h3", "sub", "Bills (" + p.bills.length + ")"));
    if (!p.bills.length) body.appendChild(el("p", "empty", "No bills recorded yet."));
    else body.appendChild(table(
      [{ label: "Bill" }, { label: "Date" }, { label: "Work value", num: true }, { label: "Retention", num: true }, { label: "At terms", num: true }, { label: "Running total", num: true }, { label: "Check" }],
      p.bills.map(function (b) {
        var row = [b.ref + " (#" + b.seq + ")", b.on, money(b.gross, cur), money(b.amount, cur), money(b.expected, cur), money(b.cumulative, cur), flagsNode(b.flags)];
        if (b.flags.length) row._class = "flagged";
        return row;
      })));

    body.appendChild(el("h3", "sub", "Releases received (" + p.releases.length + ")"));
    if (!p.releases.length) body.appendChild(el("p", "empty", "No releases recorded yet."));
    else body.appendChild(table([{ label: "Date" }, { label: "Reference" }, { label: "Amount", num: true }, { label: "Note" }],
      p.releases.map(function (r) { return [r.on, (r.ref || "—") + " (#" + r.seq + ")", money(r.amount, cur), r.note || ""]; })));

    body.appendChild(el("h3", "sub", "Guarantees (" + data.guarantees.length + ")"));
    if (!data.guarantees.length) body.appendChild(el("p", "empty", "No guarantees recorded for this project. Record them on the Guarantees tab."));
    else {
      var gl = el("ul", "reasons");
      data.guarantees.forEach(function (g) {
        var li = el("li"), h = el("div", "head2");
        h.appendChild(el("span", "chip " + LEVEL_TONE[g.level], g.closed ? (g.outcome === "invoked" ? "invoked" : "returned") : g.level === "ok" ? "in force" : "attention"));
        h.appendChild(el("span", "what", g.number + " · " + g.bank));
        h.appendChild(el("span", "amt", money(g.amount, cur)));
        li.appendChild(h);
        li.appendChild(el("span", "why2", g.flags.map(function (f) { return f.text; }).join(" ")));
        gl.appendChild(li);
      });
      body.appendChild(gl);
    }

    body.appendChild(el("h3", "sub", "Ledger history, newest first"));
    body.appendChild(el("p", "hint", "Event date is the date you gave. Recorded is when it was typed into this tool, by this computer's clock."));
    body.appendChild(table([{ label: "#" }, { label: "Entry" }, { label: "Event date" }, { label: "Recorded" }, { label: "Detail" }, { label: "Counted?" }, { label: "" }],
      data.ledger.map(function (l) {
        var status = l.counted ? "counted" : l.supersededBy ? "replaced by #" + l.supersededBy : l.withdrawnBy ? "withdrawn by #" + l.withdrawnBy : "—";
        var row = ["#" + l.seq, KIND[l.kind] || l.kind, l.on || "", localTime(l.recordedAt), ledgerDetail(l, cur), status, ledgerActions(l)];
        if (!l.counted) row._class = "gone";
        return row;
      }), "ledger"));

    var rn = el("details", "assumptions rename");
    rn.appendChild(el("summary", null, "Rename this project"));
    var grid = el("div", "row3");
    [["rn-name", "Project name", p.project.name], ["rn-client", "Client", p.project.client], ["rn-ref", "Contract reference", p.project.contractRef]].forEach(function (f) {
      var fd = el("div", "field"), lb = el("label", null, f[1]), box = el("div", "inp"), inp = el("input");
      lb.htmlFor = f[0]; inp.type = "text"; inp.id = f[0]; inp.value = f[2] || "";
      box.appendChild(inp); fd.appendChild(lb); fd.appendChild(box); grid.appendChild(fd);
    });
    rn.appendChild(grid);
    var go = el("button", "btn ghost", "Save the names");
    go.type = "button";
    go.addEventListener("click", function () {
      api("PUT", "/api/project", { id: p.project.id, name: val("rn-name"), client: val("rn-client"), contractRef: val("rn-ref") })
        .then(function () { return loadState(); }).then(function () { flash("Names saved. Nothing on the ledger is read against them.", "ok"); loadProject(); }, fail);
    });
    rn.appendChild(go);
    body.appendChild(rn);
  }

  function ledgerDetail(l, cur) {
    switch (l.kind) {
      case "terms": var t = l.terms; return pct(t.rateBP) + " retention, DLP " + t.dlpMonths + " months, pay within " + t.payDays + " days, tranches " + t.tranches.map(function (x) { return pct(x.shareBP) + " " + (TRIGGER[x.trigger] || x.trigger).toLowerCase() + (x.on ? " " + x.on : ""); }).join(" + ");
      case "bill": return l.ref + ": " + money(l.amount, cur) + " on " + money(l.gross, cur) + (l.note ? " · " + l.note : "");
      case "release": return money(l.amount, cur) + (l.ref ? " · " + l.ref : "") + (l.note ? " · " + l.note : "");
      case "completion": return l.note || "completion recorded";
      case "dlp_end": return l.note;
      case "bg": return l.ref + " · " + l.bg.bank + " · " + money(l.amount, cur) + " · expires " + dateText(l.bg.expires);
      case "bg_extend": return "guarantee #" + l.target + " now expires " + l.bg.expires;
      case "bg_close": return "guarantee #" + l.target + " " + l.bg.outcome + (l.amount ? " for " + money(l.amount, cur) : "");
      case "withdraw": return "withdrew #" + l.target + ": " + l.note;
    }
    return "";
  }

  function ledgerActions(l) {
    var box = el("span", "acts");
    if (!l.counted || l.kind === "withdraw") return box;
    if (["bill", "release", "completion", "dlp_end", "bg"].indexOf(l.kind) >= 0) {
      var c = el("button", null, "Correct");
      c.type = "button";
      c.setAttribute("aria-label", "Correct entry " + l.seq);
      c.addEventListener("click", function () { startCorrection(l); });
      box.appendChild(c);
    }
    if (l.kind !== "terms") {
      var w = el("button", "danger", "Withdraw");
      w.type = "button";
      w.setAttribute("aria-label", "Withdraw entry " + l.seq);
      w.addEventListener("click", function () {
        var why = window.prompt("Withdraw entry #" + l.seq + " (" + (KIND[l.kind] || l.kind) + ")? It stays in the history, marked withdrawn. Say why:");
        if (why === null) return;
        api("POST", "/api/entry", { kind: "withdraw", project: l.project, target: l.seq, note: why })
          .then(function (e) { flash("Entry #" + l.seq + " withdrawn by entry #" + e.seq + ".", "ok"); loadProject(); }, fail);
      });
      box.appendChild(w);
    }
    return box;
  }

  /* ---------- the terms form (used twice) ---------- */

  function termsForm(hostId, prefix) {
    var host = byId(hostId);
    var node = byId("terms-template").content.firstElementChild.cloneNode(true);
    host.appendChild(node);
    Array.prototype.forEach.call(node.querySelectorAll("[data-f]"), function (inp) {
      if (inp.tagName === "INPUT") inp.id = prefix + "-" + inp.getAttribute("data-f");
    });
    Array.prototype.forEach.call(node.querySelectorAll("label[data-for]"), function (lb) { lb.htmlFor = prefix + "-" + lb.getAttribute("data-for"); });
    var list = node.querySelector(".tranches");
    var n = 0;
    function f(name) { return node.querySelector("[data-f=" + name + "]"); }

    function addRow(tr) {
      n++;
      var id = prefix + "-tr" + n;
      var row = el("div", "tranche-row");
      function field(label, input, cls) {
        var fd = el("div", "field" + (cls ? " " + cls : "")), lb = el("label", null, label), box = el("div", "inp");
        lb.htmlFor = input.id; box.appendChild(input); fd.appendChild(lb); fd.appendChild(box); row.appendChild(fd);
        return fd;
      }
      var share = el("input"); share.type = "text"; share.inputMode = "decimal"; share.id = id + "-share"; share.className = "tr-share"; share.value = tr ? tr.share : "";
      var trig = el("select"); trig.id = id + "-trig"; trig.className = "tr-trig";
      Object.keys(TRIGGER).forEach(function (k) { var o = el("option", null, TRIGGER[k]); o.value = k; trig.appendChild(o); });
      trig.value = tr ? tr.trigger : "completion";
      var on = el("input"); on.type = "date"; on.id = id + "-on"; on.className = "tr-on"; on.value = tr && tr.on ? tr.on : "";
      var label = el("input"); label.type = "text"; label.id = id + "-label"; label.className = "tr-label"; label.value = tr && tr.label ? tr.label : "";
      field("Share %", share);
      field("Falls due", trig);
      var onField = field("Date", on);
      field("Label (optional)", label);
      function sync() { onField.hidden = trig.value !== "date"; if (trig.value !== "date") on.value = ""; }
      trig.addEventListener("change", sync); sync();
      var rm = el("button", "btn ghost small", "Remove");
      rm.type = "button"; rm.setAttribute("aria-label", "Remove this tranche");
      rm.addEventListener("click", function () { list.removeChild(row); });
      row.appendChild(rm);
      list.appendChild(row);
    }
    node.querySelector("[data-act=add-tranche]").addEventListener("click", function () { addRow(); });
    node.querySelector("[data-act=half-half]").addEventListener("click", function () {
      clear(list);
      addRow({ share: "50", trigger: "completion", label: "First half, on completion" });
      addRow({ share: "50", trigger: "dlp_end", label: "Second half, at the end of the DLP" });
    });

    return {
      get: function () {
        return {
          rate: f("rate").value, cap: f("cap").value, contractValue: f("value").value,
          dlpMonths: f("dlp").value, payDays: f("pay").value, clauseRef: f("clause").value,
          tranches: Array.prototype.map.call(list.querySelectorAll(".tranche-row"), function (r) {
            return { share: r.querySelector(".tr-share").value, trigger: r.querySelector(".tr-trig").value, on: r.querySelector(".tr-on").value, label: r.querySelector(".tr-label").value };
          })
        };
      },
      set: function (t) {
        clear(list);
        if (!t) { f("rate").value = f("cap").value = f("value").value = f("dlp").value = f("pay").value = f("clause").value = ""; return; }
        f("rate").value = (t.rateBP / 100).toString();
        f("cap").value = t.capBP ? (t.capBP / 100).toString() : "";
        f("value").value = t.contractValue ? plain(t.contractValue) : "";
        f("dlp").value = t.dlpMonths; f("pay").value = t.payDays; f("clause").value = t.clauseRef || "";
        t.tranches.forEach(function (x) { addRow({ share: (x.shareBP / 100).toString(), trigger: x.trigger, on: x.on, label: x.label }); });
      }
    };
  }
  var newTerms = termsForm("terms-new-host", "nt");
  var editTerms = termsForm("terms-edit-host", "et");

  /* ---------- record ---------- */

  var forms = Array.prototype.slice.call(document.querySelectorAll(".kindform"));
  function showKind() {
    var k = val("rec-kind");
    forms.forEach(function (fm) { fm.hidden = fm.getAttribute("data-kind") !== k; });
    if (k === "terms") loadTermsForEdit();
    drawRecordHints();
  }
  var RECORD_FIELDS = ["bill-ref", "bill-on", "bill-gross", "bill-amount", "bill-note", "rel-on", "rel-amount", "rel-ref", "rel-note", "comp-on", "comp-note", "dlp-on", "dlp-note"];
  function resetRecord() {
    correcting = null;
    byId("correcting").hidden = true;
    byId("rec-kind").disabled = false;
    RECORD_FIELDS.forEach(function (id) { setVal(id, ""); });
  }
  byId("rec-kind").addEventListener("change", showKind);
  // A different project makes every typed field and any correction meaningless.
  byId("rec-project").addEventListener("change", function () { resetRecord(); pick(val("rec-project")); showKind(); });
  byId("correct-cancel").addEventListener("click", function () { resetRecord(); showKind(); });

  function loadTermsForEdit() {
    var id = val("rec-project");
    if (!id) { editTerms.set(null); return; }
    api("GET", "/api/project" + q({ id: id })).then(function (d) { editTerms.set(d.position.terms); }, fail);
  }

  function drawRecordHints() {
    var hint = byId("bill-expect"), id = val("rec-project");
    hint.textContent = "";
    if (!id) return;
    api("GET", "/api/project" + q({ id: id })).then(function (d) {
      var t = d.position.terms;
      hint.textContent = "This project's terms: " + pct(t.rateBP) + " of the work value. The check against them is shown on the Projects tab once the bill is recorded. Amounts are in " + d.position.project.currency + ".";
    }, fail);
  }

  function startCorrection(l) {
    if (l.kind === "bg") return startBGCorrection(l);
    show("record");
    pick(l.project);
    resetRecord();
    setVal("rec-kind", l.kind);
    showKind();
    correcting = { kind: l.kind, seq: l.seq };
    byId("rec-kind").disabled = true;
    byId("correcting").hidden = false;
    byId("correcting-text").textContent = "Correcting entry #" + l.seq + " (" + KIND[l.kind] + "). Saving adds a new entry that replaces it; #" + l.seq + " stays in the history.";
    if (l.kind === "bill") { setVal("bill-ref", l.ref); setVal("bill-on", l.on); setVal("bill-gross", plain(l.gross)); setVal("bill-amount", plain(l.amount)); setVal("bill-note", l.note); }
    if (l.kind === "release") { setVal("rel-on", l.on); setVal("rel-amount", plain(l.amount)); setVal("rel-ref", l.ref); setVal("rel-note", l.note); }
    if (l.kind === "completion") { setVal("comp-on", l.on); setVal("comp-note", l.note); }
    if (l.kind === "dlp_end") { setVal("dlp-on", l.on); setVal("dlp-note", l.note); }
  }

  byId("rec-save").addEventListener("click", function () {
    var project = val("rec-project"), kind = val("rec-kind");
    if (!project) { flash("Choose the project first.", "bad"); return; }
    var body = { kind: kind, project: project, supersedes: correcting ? correcting.seq : 0 };
    var p = Promise.resolve();
    if (kind === "bill") { body.ref = val("bill-ref"); body.on = val("bill-on"); body.gross = val("bill-gross"); body.amount = val("bill-amount"); body.note = val("bill-note"); }
    if (kind === "release") { body.on = val("rel-on"); body.amount = val("rel-amount"); body.ref = val("rel-ref"); body.note = val("rel-note"); }
    if (kind === "completion") { body.on = val("comp-on"); body.note = val("comp-note"); }
    if (kind === "dlp_end") { body.on = val("dlp-on"); body.note = val("dlp-note"); }
    if (kind === "terms") body.terms = editTerms.get();
    // Completion, a stated DLP end and the terms each have one current version: replacing it is a correction.
    if (!correcting && (kind === "terms" || kind === "completion" || kind === "dlp_end")) {
      p = api("GET", "/api/project" + q({ id: project })).then(function (d) {
        if (kind === "terms") { body.supersedes = d.position.termsSeq; return; }
        d.ledger.forEach(function (l) { if (l.counted && l.kind === kind) body.supersedes = l.seq; });
      });
    }
    p.then(function () { return api("POST", "/api/entry", body); }).then(function (e) {
      var msg = (KIND[e.kind] || e.kind) + " recorded as entry #" + e.seq + (e.supersedes ? ", replacing #" + e.supersedes : "") + ".";
      resetRecord(); showKind();
      if (e.kind !== "bill") { flash(msg, "ok"); return; }
      return api("GET", "/api/project" + q({ id: project })).then(function (d) {
        var line = null;
        d.position.bills.forEach(function (b) { if (b.seq === e.seq) line = b; });
        if (line && line.flags.length) flash(msg + " Check: " + line.flags.join(" "), "bad");
        else flash(msg + " It matches the terms.", "ok");
      });
    }).catch(fail);
  });

  /* ---------- guarantees ---------- */

  function purposeLabel(v) { var l = v; state.purposes.forEach(function (p) { if (p.value === v) l = p.label; }); return l; }
  var BG_FIELDS = ["bg-number", "bg-bank", "bg-amount", "bg-issued", "bg-expires", "bg-claim", "bg-needed", "bg-note"];
  function resetBGForm() {
    bgCorrecting = null;
    byId("bg-correcting").hidden = true;
    byId("bg-project").disabled = false;
    byId("bg-form-title").textContent = "Record a guarantee";
    BG_FIELDS.forEach(function (id) { setVal(id, ""); });
  }
  byId("bg-correct-cancel").addEventListener("click", resetBGForm);
  byId("bg-project").addEventListener("change", function () { if (!bgCorrecting) pick(val("bg-project")); });

  function startBGCorrection(l) {
    show("bg");
    pick(l.project);
    resetBGForm();
    bgCorrecting = l.seq;
    byId("bg-project").disabled = true;
    byId("bg-correcting").hidden = false;
    byId("bg-correcting-text").textContent = "Correcting the details in entry #" + l.seq + ". Extensions and the close stay attached to the guarantee.";
    byId("bg-form-title").textContent = "Correct guarantee details";
    setVal("bg-purpose", l.bg.purpose); setVal("bg-number", l.ref); setVal("bg-bank", l.bg.bank); setVal("bg-amount", plain(l.amount));
    setVal("bg-issued", l.on); setVal("bg-expires", l.bg.expires); setVal("bg-claim", l.bg.claimUntil); setVal("bg-needed", l.bg.neededUntil); setVal("bg-note", l.note);
    byId("bg-number").focus();
  }

  byId("bg-save").addEventListener("click", function () {
    var project = val("bg-project");
    if (!project) { flash("Choose the project first.", "bad"); return; }
    api("POST", "/api/entry", { kind: "bg", project: project, supersedes: bgCorrecting || 0, ref: val("bg-number"), on: val("bg-issued"), amount: val("bg-amount"), note: val("bg-note"),
      bg: { purpose: val("bg-purpose"), bank: val("bg-bank"), expires: val("bg-expires"), claimUntil: val("bg-claim"), neededUntil: val("bg-needed") } })
      .then(function (e) { flash("Guarantee " + e.ref + " recorded as entry #" + e.seq + ".", "ok"); resetBGForm(); drawGuarantees(); }, fail);
  });

  function drawGuarantees() {
    return api("GET", "/api/guarantees" + q({ asOf: asOf() })).then(function (res) {
      var host = byId("bg-list");
      clear(host);
      if (!res.guarantees.length) {
        host.appendChild(el("p", "empty", "No guarantees recorded. An empty list means none were entered, not that none are out with a client."));
        return;
      }
      host.appendChild(el("p", "k2", "As of " + res.asOf + ". Open guarantees first, worst first."));
      res.guarantees.forEach(function (g) { host.appendChild(bgCard(g)); });
    }, fail);
  }

  function bgCard(g) {
    var card = el("div", "bgcard lv-" + g.level), cur = g.currency;
    var h = el("div", "head2");
    h.appendChild(el("span", "chip " + LEVEL_TONE[g.level], g.closed ? (g.outcome === "invoked" ? "invoked" : "returned") : g.level === "ok" ? "in force" : g.level === "bad" ? "act now" : "attention"));
    h.appendChild(el("span", "what", g.number + " · " + g.bank));
    h.appendChild(el("span", "amt", money(g.amount, cur)));
    card.appendChild(h);
    card.appendChild(el("p", "where", g.projectName + " · " + purposeLabel(g.purpose) + " · guarantee #" + g.id));
    var dl = el("dl", "facts");
    [["Issued", dateText(g.issued)], ["Expires", dateText(g.expires) + (g.extensions ? " (extended " + g.extensions + "×)" : "")],
     ["Claims until", g.claimUntil || "not stated"], ["Needed until", (g.neededUntil || "unknown") + " — " + g.neededBasis]].forEach(function (f) {
      var d = el("div"); d.appendChild(el("dt", null, f[0])); d.appendChild(el("dd", null, f[1])); dl.appendChild(d);
    });
    card.appendChild(dl);
    var ul = el("ul", "flags");
    g.flags.forEach(function (f) { ul.appendChild(el("li", "lv-" + f.level, f.text)); });
    card.appendChild(ul);
    if (g.closed) return card;

    var acts = el("div", "btnrow"), slot = el("div", "inline-form");
    function button(text, fn) { var b = el("button", "btn ghost small", text); b.type = "button"; b.addEventListener("click", fn); acts.appendChild(b); }
    function mini(fields, saveText, send) {
      clear(slot);
      var grid = el("div", "row3"), inputs = {};
      fields.forEach(function (f) {
        var fd = el("div", "field"), lb = el("label", null, f.label), box = el("div", "inp"), inp = el("input");
        inp.type = f.type; inp.id = "g" + g.id + "-" + f.key; lb.htmlFor = inp.id;
        if (f.type === "text") inp.inputMode = "decimal";
        if (f.value) inp.value = f.value;
        inputs[f.key] = inp;
        box.appendChild(inp); fd.appendChild(lb); fd.appendChild(box); grid.appendChild(fd);
      });
      slot.appendChild(grid);
      var go = el("button", "btn primary small", saveText);
      go.type = "button";
      go.addEventListener("click", function () {
        var v = {}; Object.keys(inputs).forEach(function (k) { v[k] = inputs[k].value; });
        api("POST", "/api/entry", send(v)).then(function (e) { flash("Recorded as entry #" + e.seq + ".", "ok"); drawGuarantees(); }, fail);
      });
      slot.appendChild(go);
      inputs[fields[0].key].focus();
    }
    var today = state.today;
    button("Record an extension", function () {
      mini([{ key: "expires", label: "New expiry date", type: "date" }, { key: "claim", label: "New claim end (if stated)", type: "date" }, { key: "on", label: "Amendment dated", type: "date", value: today }],
        "Save the extension", function (v) { return { kind: "bg_extend", project: g.project, target: g.id, on: v.on, bg: { expires: v.expires, claimUntil: v.claim } }; });
    });
    button("Mark returned", function () {
      mini([{ key: "on", label: "Original or discharge received on", type: "date", value: today }],
        "Save as returned", function (v) { return { kind: "bg_close", project: g.project, target: g.id, on: v.on, bg: { outcome: "returned" } }; });
    });
    button("Mark invoked", function () {
      mini([{ key: "on", label: "Invoked on", type: "date", value: today }, { key: "amount", label: "Amount encashed", type: "text" }],
        "Save as invoked", function (v) { return { kind: "bg_close", project: g.project, target: g.id, on: v.on, amount: v.amount, bg: { outcome: "invoked" } }; });
    });
    card.appendChild(acts);
    card.appendChild(slot);
    return card;
  }

  /* ---------- statement ---------- */

  byId("st-project").addEventListener("change", function () { pick(val("st-project")); drawStatement(); });
  byId("st-ask").addEventListener("change", drawStatement);
  byId("st-print").addEventListener("click", function () { window.print(); });

  // Two draws can overlap (a window focus and a tab click): only the latest
  // may render, or the printed letter carries two statements.
  var statementDraw = 0;
  function drawStatement() {
    var host = byId("statement"), id = val("st-project"), mine = ++statementDraw;
    clear(host);
    if (!id) { host.appendChild(el("p", "empty", "Choose a project to prepare its claim.")); return Promise.resolve(); }
    return api("GET", "/api/statement" + q({ project: id, asOf: asOf() })).then(function (res) {
      if (mine !== statementDraw) return;
      clear(host);
      renderStatement(host, res.statement, res.generatedAt);
    }, fail);
  }

  function renderStatement(host, st, generatedAt) {
    var p = st.position, cur = p.project.currency, all = val("st-ask") === "all";
    if (!st.ready) {
      var d = el("div", "draft");
      d.appendChild(el("p", "stamp", "DRAFT — do not send"));
      p.warnings.forEach(function (w) { d.appendChild(el("p", null, w)); });
      host.appendChild(d);
    }
    var from = el("div", "st-from");
    from.appendChild(el("p", "st-name", st.contractor.name || "Your business name (set it under Settings & data)"));
    if (st.contractor.address) from.appendChild(el("p", null, st.contractor.address));
    host.appendChild(from);
    host.appendChild(el("p", null, "To: " + p.project.client));
    host.appendChild(el("p", null, "Date: " + p.asOf));
    host.appendChild(el("h3", "st-title", "Statement of retention money and claim for release"));
    host.appendChild(el("p", null, "Project: " + p.project.name + (p.project.contractRef ? " · Contract: " + p.project.contractRef : "")));
    host.appendChild(el("p", null, "Retention terms as we hold them: " + pct(p.terms.rateBP) + " of each bill" + (p.terms.clauseRef ? " (" + p.terms.clauseRef + ")" : "") +
      "; defects liability period " + p.terms.dlpMonths + " months from completion on " + dateText(p.completion) + ", ending " + dateText(p.dlpEnd) + "; payable within " + p.terms.payDays + " days of falling due."));

    var due = p.tranches.filter(function (t) { return t.status === "due" || t.status === "overdue"; });
    var claim = el("div", "st-claim");
    if (p.claimableNow > 0) {
      claim.appendChild(el("p", "st-ask", "We request release of " + money(p.claimableNow, cur) + "."));
      due.forEach(function (t) {
        claim.appendChild(el("p", null, "• " + t.label + ": " + money(t.outstanding, cur) + ", fell due on " + t.triggerOn + ", payable by " + t.payBy +
          (t.status === "overdue" ? " — now " + t.days + " days overdue" : "") + "."));
      });
    } else {
      claim.appendChild(el("p", "st-ask", "No retention is due for release as of " + p.asOf + "."));
    }
    if (all || p.claimableNow === 0) {
      p.tranches.filter(function (t) { return t.status === "not_due" || t.status === "undated"; }).forEach(function (t) {
        claim.appendChild(el("p", null, "• Still held: " + t.label + ", " + money(t.outstanding, cur) + (t.status === "undated" ? " — date not yet fixed (" + t.why + ")" : ", falls due " + t.triggerOn + ", payable by " + t.payBy) + "."));
      });
    }
    host.appendChild(claim);

    host.appendChild(el("h4", null, "Retention deducted"));
    host.appendChild(table([{ label: "Bill" }, { label: "Date" }, { label: "Work value", num: true }, { label: "Retention", num: true }, { label: "Running total", num: true }],
      p.bills.map(function (b) { return [b.ref, b.on, money(b.gross, cur), money(b.amount, cur), money(b.cumulative, cur)]; })
        .concat([(function () { var r = ["Total", "", "", money(p.deducted, cur), ""]; r._class = "total"; return r; })()])));
    host.appendChild(el("h4", null, "Retention released to us"));
    if (!p.releases.length) host.appendChild(el("p", null, "None so far."));
    else host.appendChild(table([{ label: "Date" }, { label: "Reference" }, { label: "Amount", num: true }],
      p.releases.map(function (r) { return [r.on, r.ref || "", money(r.amount, cur)]; })
        .concat([(function () { var r = ["Total", "", money(p.released, cur)]; r._class = "total"; return r; })()])));
    host.appendChild(el("p", "st-held", "Retention held by you as of " + p.asOf + ": " + money(p.held, cur) + "."));
    host.appendChild(el("h4", null, "Release schedule"));
    host.appendChild(table([{ label: "Tranche" }, { label: "Share" }, { label: "Falls due" }, { label: "Pay by" }, { label: "Amount", num: true }, { label: "Released", num: true }, { label: "Outstanding", num: true }, { label: "Status" }],
      p.tranches.map(function (t) { return [t.label, pct(t.shareBP), dateText(t.triggerOn), dateText(t.payBy), money(t.amount, cur), money(t.covered, cur), money(t.outstanding, cur), STATUS[t.status]]; })));

    var open = st.guarantees.filter(function (g) { return !g.closed; });
    if (open.length) {
      host.appendChild(el("h4", null, "Our bank guarantees with you"));
      open.forEach(function (g) {
        var over = g.returnDue;
        host.appendChild(el("p", null, "• " + g.number + " (" + g.bank + "), " + money(g.amount, cur) + ", " + purposeLabel(g.purpose).toLowerCase() + ", expires " + dateText(g.expires) + "." +
          (over ? " Its purpose ended on " + g.neededUntil + ": please return the original or confirm discharge in writing." : "")));
      });
    }
    host.appendChild(el("p", "st-foot", "Prepared from our own records with HoldBack (Open MSME) at " + localTime(generatedAt) + ". This is the tool's own working layout, not a form prescribed by any law or by the contract. Check every figure against the certified bills and the contract before sending."));
  }

  /* ---------- new project ---------- */

  byId("np-save").addEventListener("click", function () {
    api("POST", "/api/project", { name: val("np-name"), client: val("np-client"), contractRef: val("np-ref"), currency: val("np-currency"), terms: newTerms.get() })
      .then(function (p) {
        ["np-name", "np-client", "np-ref"].forEach(function (id) { setVal(id, ""); });
        newTerms.set(null);
        return loadState().then(function () { pick(p.id); show("project"); flash("Project " + p.name + " created with its terms as entry #1 of its ledger. Record its bills next.", "ok"); });
      }).catch(fail);
  });

  /* ---------- settings ---------- */

  byId("set-save").addEventListener("click", function () {
    api("PUT", "/api/settings", { name: val("set-name"), address: val("set-address"), alertDays: val("set-days") })
      .then(function () { return loadState(); }).then(function () { flash("Settings saved.", "ok"); }, fail);
  });

  /* ---------- start ---------- */

  loadState().then(function () { showKind(); refresh(); }, fail);
})();
