// testease web interface. Every page is built from the server's JSON with
// DOM calls, never by pasting record text into HTML: a record holds whatever
// a target printed.
"use strict";

const main = document.getElementById("main");
let timer = null; // the current page's refresh, stopped when the page changes
// me is who is signed in and what they may do. Without sign-in, the person
// at this machine may do everything.
let me = { sign_in: false, signed_in: true, can_judge: true, can_start: true };

// h builds an element. attrs sets properties, except on* (listeners) and
// class/for/data-* (attributes). Children may be strings, nodes or arrays.
function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class" || k === "for" || k.startsWith("data-") || k.startsWith("aria-")) el.setAttribute(k, v);
    else el[k] = v;
  }
  append(el, children);
  return el;
}
function append(el, children) {
  for (const c of children.flat(Infinity)) {
    if (c === undefined || c === null || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
}
const pill = (text, tone) => h("span", { class: "pill " + (tone || "neutral") }, text);
const qs = (o) => new URLSearchParams(o).toString();
const recordLink = (path) => "#/run?" + qs({ path });

async function api(path, opts) {
  const res = await fetch(path, opts);
  const type = res.headers.get("Content-Type") || "";
  const body = type.includes("json") ? await res.json() : await res.text();
  if (res.status === 401 && me.sign_in) { showSignIn(); throw new Error("Sign in to continue."); }
  if (!res.ok) throw new Error((body && body.error) || body || res.statusText);
  return body;
}
function post(path, data) {
  return api(path, {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-Testease": "1" },
    body: JSON.stringify(data || {}),
  });
}

// fill replaces an element's children, skipping the absent ones that
// replaceChildren would print as "null".
function fill(el, ...children) {
  el.replaceChildren();
  append(el, children);
  return el;
}
function show(...nodes) {
  fill(main, nodes);
}
function showError(err) {
  show(h("div", { class: "error" }, String(err.message || err)));
}
function bar(title, ...right) {
  return h("header", { class: "bar" }, title, h("span", { class: "spacer" }), right);
}
function every(ms, f) {
  timer = setInterval(f, ms);
}

// ---------------------------------------------------------------- routing

const routes = {
  runs: pageRuns,
  run: pageRun,
  compare: pageCompare,
  live: pageLive,
  scenarios: pageScenarios,
  scenario: pageScenario,
  edit: pageEdit,
  inputs: pageInputs,
  jobs: pageJobs,
  job: pageJob,
  batches: pageBatches,
  campaigns: pageCampaigns,
  settings: pageSettings,
};
const sectionOf = { run: "runs", compare: "runs", live: "runs", scenario: "scenarios", edit: "scenarios", job: "jobs" };

function route() {
  clearInterval(timer);
  timer = null;
  const hash = location.hash.replace(/^#\/?/, "") || "runs";
  const [name, query] = hash.split("?");
  const params = new URLSearchParams(query || "");
  const page = routes[name] || pageRuns;
  const section = sectionOf[name] || name;
  for (const a of document.querySelectorAll("#side a[data-section]")) {
    a.classList.toggle("on", a.dataset.section === section);
  }
  Promise.resolve(page(params)).catch(showError);
  main.focus({ preventScroll: true });
}
window.addEventListener("hashchange", route);

async function boot() {
  try { me = await api("/api/me"); } catch (e) { showError(e); return; }
  if (me.sign_in && !me.signed_in) { showSignIn(); return; }
  if (me.sign_in) showAccount();
  try {
    const info = await api("/api/info");
    document.getElementById("runs-dir").textContent = info.runs_dir;
  } catch (e) { /* the page will say what failed */ }
  route();
  countRunning();
  setInterval(countRunning, 5000);
}

// showSignIn replaces everything with the sign-in button: nothing here is
// readable without signing in.
function showSignIn() {
  clearInterval(timer);
  document.getElementById("side").hidden = true;
  fill(main, h("div", { class: "signin" },
    h("img", { src: "icon.svg", alt: "" }),
    h("h1", {}, "testease"),
    h("p", { class: "muted" }, "Sign in with your work account to see runs and records."),
    h("a", { class: "button primary", href: me.sign_in_path + "?next=" + encodeURIComponent("/") }, "Sign in")));
}

function showAccount() {
  const where = document.querySelector("#side .where");
  where.prepend(h("div", { class: "account" },
    h("div", { class: "label" }, me.can_start ? "Operator" : "Viewer"),
    h("div", { class: "email" }, me.email),
    h("button", {
      class: "link", onclick: async () => {
        const res = await fetch("/auth/logout", { method: "POST", headers: { "X-Testease": "1" } });
        const body = res.status === 200 ? await res.json().catch(() => ({})) : {};
        location.href = body.logout_url || "/";
      },
    }, "Sign out")));
}

async function countRunning() {
  try {
    const jobs = await api("/api/jobs");
    const n = jobs.filter((j) => !j.done).length;
    document.getElementById("running-count").textContent = n ? String(n) : "";
  } catch (e) { /* keep the last count */ }
}

// ------------------------------------------------------------------- Runs

const filters = { scenario: "", outcome: "", q: "" };

async function pageRuns() {
  const draw = (data) => {
    const scenarios = [...new Set(data.runs.map((r) => r.scenario))].sort();
    const outcomes = ["passed", "failed", "measurement broke", "not judged", "did not finish"];
    const chosen = new Set();
    const compareBtn = h("button", {
      class: "primary", disabled: true,
      onclick: () => { location.hash = "#/compare?" + [...chosen].map((p) => "path=" + encodeURIComponent(p)).join("&"); },
    }, "Compare…");
    const update = () => {
      compareBtn.disabled = chosen.size < 2;
      compareBtn.textContent = chosen.size >= 2 ? `Compare ${chosen.size} runs` : "Compare…";
    };
    const shown = data.runs.filter((r) =>
      (!filters.scenario || r.scenario === filters.scenario) &&
      (!filters.outcome || r.outcome === filters.outcome) &&
      (!filters.q || (r.id + " " + r.verdict + " " + r.status).toLowerCase().includes(filters.q.toLowerCase())));
    const select = (key, any, values) => h("select", {
      onchange: (e) => { filters[key] = e.target.value; draw(data); },
    }, h("option", { value: "" }, any), values.map((v) => h("option", { value: v, selected: filters[key] === v }, v)));
    const search = h("input", {
      type: "search", placeholder: "Search runs", value: filters.q,
      oninput: (e) => { filters.q = e.target.value; clearTimeout(search.t); search.t = setTimeout(() => draw(data), 250); },
    });

    const histories = data.histories.length ? h("div", { class: "histories" }, data.histories.slice(0, 6).map((hi) =>
      h("div", { class: "history" },
        h("div", { class: "name" }, h("span", {}, hi.scenario),
          h("span", { class: "muted small" }, hi.pass_rate == null ? "not judged" : Math.round(hi.pass_rate * 100) + "% passed", " · ", hi.runs + (hi.runs === 1 ? " run" : " runs"))),
        h("div", { class: "strip" }, hi.points.map((p) => h("a", { class: p.tone, href: recordLink(p.path), title: p.id + ": " + p.outcome }))),
      ))) : null;

    const table = shown.length ? h("table", { class: "list" },
      h("thead", {}, h("tr", {}, h("th", {}, ""), ["Run", "Measured", "Status", "Latest verdict", "Target fate"].map((t) => h("th", {}, t)))),
      h("tbody", {}, shown.map((r) => h("tr", { class: "link", onclick: (e) => { if (e.target.type !== "checkbox") location.hash = recordLink(r.path); } },
        h("td", {}, h("input", {
          type: "checkbox", "aria-label": "Pick " + r.id + " to compare",
          onchange: (e) => { e.target.checked ? chosen.add(r.path) : chosen.delete(r.path); update(); },
        })),
        h("td", { class: "id" }, r.id),
        h("td", {}, r.measured),
        h("td", {}, pill(r.status, r.status_tone)),
        h("td", {}, r.verdict === "not judged" ? h("span", { class: "muted" }, r.verdict) : pill(r.verdict, r.verdict_tone)),
        h("td", {}, r.fates),
      )))) : h("div", { class: "message" }, data.runs.length ? "No run matches these filters." : "No records here yet. Start one from Scenarios, or with testease run.");

    show(
      bar(h("h1", {}, "Runs"), h("span", { class: "muted" }, `${shown.length} of ${data.runs.length} records`), compareBtn,
        h("button", { onclick: () => pageRuns(), title: "Read the runs directory again" }, "Refresh")),
      histories,
      h("div", { class: "filters" }, select("scenario", "Every scenario", scenarios), select("outcome", "Any outcome", outcomes), search),
      table,
      h("footer", { class: "note" }, "Status is what the run measured. Verdicts come only from judges; a run with no verdict has not been judged yet."),
    );
    if (document.activeElement !== search && filters.q) search.focus();
  };
  draw(await api("/api/runs"));
}

// ----------------------------------------------------------------- A record

async function pageRun(params) {
  const path = params.get("path");
  const d = await api("/api/run?" + qs({ path }));
  let chosen = Math.max(0, d.steps.findIndex((s) => s.tone === "bad"));
  let tab = "stdout";

  const judge = !me.can_judge ? null : h("button", {
    onclick: async () => {
      judge.disabled = true;
      try { const j = await post("/api/jobs", { kind: "judge", path }); location.hash = "#/job?" + qs({ id: j.id }); } catch (e) { showError(e); }
    },
  }, "Judge");
  const head = bar(
    h("span", {}, h("a", { href: d.parent ? recordLink(d.parent) : "#/runs" }, d.parent ? "← Matrix run" : "← Runs"), " / ", h("span", { class: "crumb" }, d.id)),
    pill(d.status, d.status_tone),
    d.running ? h("a", { class: "button primary", href: "#/live?" + qs({ path }) }, "Watch live") : null,
    judge,
    h("a", { class: "button", href: "#/runs" , onclick: () => { filters.scenario = d.scenario; } }, "Other runs of " + d.scenario),
  );
  const sub = h("div", { class: "sub" }, `Scenario ${d.scenario} · Events ${short(d.events_hash)}` + (d.tool ? ` · testease ${d.tool}` : "") + (d.runner ? ` · on ${d.runner}` : ""));

  const right = h("div", { class: "panel" },
    h("section", {}, h("h3", {}, "Verdicts"),
      d.verdicts.length ? d.verdicts.map((v) => h("p", {}, pill(v.name + " " + v.verdict, v.tone), v.current ? "" : h("span", { class: "muted small" }, " over earlier events"))) :
        (d.cell_verdict_lines || []).length ? null : h("p", { class: "muted" }, "Not judged yet. A run has no verdict until a judge reads it."),
      (d.cell_verdict_lines || []).map((l) => h("p", {}, l))),
    h("section", {}, h("h3", {}, "Target"),
      d.targets && d.targets.length ? d.targets.map((t) => h("p", {}, h("b", {}, t.host), " ", t.fate, t.ref ? h("span", { class: "muted small mono" }, " " + t.ref) : "")) :
        h("p", { class: "muted" }, d.matrix ? "Targets are resolved in each cell. Open a cell to see its targets." : "No target recorded.")),
    Object.keys(d.params || {}).length ? h("section", {}, h("h3", {}, "Params"),
      h("dl", { class: "facts" }, Object.entries(d.params).sort().map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]))) : null,
    d.inputs && d.inputs.length ? h("section", {}, h("h3", {}, "Inputs"),
      h("dl", { class: "facts" }, d.inputs.map((i) => [h("dt", {}, "@" + i.name),
        h("dd", { title: i.requested_path }, h("span", { class: "mono" }, shortSha(i.sha256)), " · " + byteSize(i.size),
          i.git_commit ? " · commit " + i.git_commit.slice(0, 10) : "", h("div", { class: "muted small mono" }, i.requested_path))]))) : null,
    h("section", {}, h("h3", {}, "Read notes"),
      d.notes && d.notes.length ? d.notes.map((n) => h("p", {}, n)) : h("p", { class: "muted" }, "None. The record read cleanly.")),
  );

  if (d.matrix) {
    show(head, sub, h("div", { class: "record", style: "grid-template-columns: minmax(0,1fr) minmax(220px,300px)" }, matrixGrid(d.matrix), right));
    if (d.running) every(5000, () => route());
    return;
  }

  const list = h("ul", { class: "steps" });
  const center = h("div", {});
  const drawList = () => fill(list, d.steps.map((s, i) => h("li", {
    class: i === chosen ? "on" : "", onclick: () => { chosen = i; drawList(); drawStep(); },
  }, h("span", { class: "lbl" }, `${s.seq} · ${s.label}`), pill(s.status || "running", s.status ? s.tone : "active"))));
  const drawStep = async () => {
    const s = d.steps[chosen];
    if (!s) { fill(center, h("div", { class: "message" }, "This run recorded no steps.")); return; }
    const tabs = h("div", { class: "tabs" }, ["stdout", "stderr", "facts"].map((t) =>
      h("button", { class: t === tab ? "on" : "", onclick: () => { tab = t; drawStep(); } }, t === "facts" ? `Facts (${(s.facts || []).length})` : t)));
    const meta = h("div", { class: "muted" }, [`on ${s.host}`, s.probe ? `probe ${s.probe}` : "", s.rc != null ? `rc ${s.rc}` : "", s.duration].filter(Boolean).join(" · "));
    const body = h("div", {}, h("pre", { class: "out" }, "…"));
    fill(center, h("h2", { style: "font-size:16px;margin:0" }, `${s.seq} · ${s.label}`), meta,
      s.claim ? h("p", { class: "claim" }, s.claim) : null, tabs, body);
    if (tab === "facts") {
      fill(body, (s.facts || []).length ? h("dl", { class: "facts" }, s.facts.map((f) => [h("dt", {}, f.key), h("dd", {}, f.value)])) : h("p", { class: "muted" }, "This step read no facts."));
      return;
    }
    const file = tab === "stdout" ? s.stdout : s.stderr;
    if (!file) { body.firstChild.textContent = `(this step recorded no ${tab})`; return; }
    try { body.firstChild.textContent = await api("/api/output?" + qs({ path, file })); } catch (e) { body.firstChild.textContent = String(e.message); }
  };
  drawList();
  drawStep();
  show(head, sub, h("div", { class: "record" }, list, center, right));
  if (d.running) every(5000, async () => {
    const now = await api("/api/run?" + qs({ path }));
    if (now.status !== d.status || now.steps.length !== d.steps.length) route();
  });
}

function short(hash) {
  if (!hash) return "—";
  const [alg, hex] = hash.includes(":") ? hash.split(":") : ["", hash];
  return (alg ? alg + ":" : "") + hex.slice(0, 4) + "…" + hex.slice(-4);
}

function matrixGrid(m) {
  const tile = (c) => c.present ? h("a", { class: c.tone, href: recordLink(c.path), title: c.key + (c.by ? " · judged by " + c.by : "") }, c.word) : h("span", { class: "empty", title: c.key + ": no cell" }, "—");
  const singleColumn = m.cols.length === 1 && m.cols[0] === "";
  return h("div", {},
    h("p", {}, h("b", {}, m.summary)),
    h("div", { class: "legend" }, h("span", { class: "good" }, "passed"), h("span", { class: "bad" }, "failed"), h("span", { class: "broken" }, "measurement broke"), h("span", {}, "not judged or unfinished")),
    !singleColumn && m.row_axis ? h("p", { class: "muted" }, `${m.row_axis} down the side, ${m.col_axes.join(" · ")} across. Open a cell to see its record.`) : null,
    h("table", { class: "grid" },
      h("thead", {}, h("tr", {}, h("th", { class: "axis" }, m.row_axis || "cell"), singleColumn ? h("th", {}, "") : m.cols.map((c) => h("th", {}, c)))),
      h("tbody", {}, m.rows.map((r, i) => h("tr", {}, h("th", { style: "text-align:left" }, r), m.cells[i].map((c) => h("td", {}, tile(c))))))),
    (m.unplaced || []).length ? [h("p", { class: "muted" }, "Cells outside the recorded scope:"), h("div", { class: "filters" }, m.unplaced.map(tile))] : null,
  );
}

// ---------------------------------------------------------------- Compare

async function pageCompare(params) {
  const paths = params.getAll("path");
  const c = await api("/api/compare?" + paths.map((p) => "path=" + encodeURIComponent(p)).join("&"));
  let all = false;
  const table = h("div", {});
  const draw = () => {
    let section = "";
    const rows = [];
    for (const r of c.rows) {
      if (!all && !r.Differs) continue;
      if (r.Section !== section) {
        section = r.Section;
        rows.push(h("tr", { class: "heading" }, h("td", { colSpan: c.runs.length + 1 }, section)));
      }
      rows.push(h("tr", {}, h("td", { class: "mono" }, r.Name), r.Values.map((v, i) => h("td", { class: "mono" + (r.Changed[i] ? " changed" : "") }, v || "—"))));
    }
    fill(table, rows.length ? h("table", { class: "list diff" },
      h("thead", {}, h("tr", {}, h("th", {}, ""), c.runs.map((r) => h("th", {}, h("a", { href: recordLink(r.path), class: "mono" }, r.id))))),
      h("tbody", {}, rows)) : h("div", { class: "message" }, "Nothing recorded differs."));
  };
  draw();
  show(
    bar(h("span", {}, h("a", { href: "#/runs" }, "← Runs"), " / ", h("b", {}, `Comparing ${c.runs.length} runs`)),
      h("label", { class: "check" }, h("input", { type: "checkbox", onchange: (e) => { all = e.target.checked; draw(); } }), "Show everything, not only what differs")),
    h("h3", {}, "What went in"), h("ul", { class: "explain" }, c.went_in.map((l) => h("li", {}, l))),
    c.came_out.length ? [h("h3", {}, "What came out"), h("ul", { class: "explain" }, c.came_out.map((l) => h("li", {}, l)))] : null,
    table,
    h("footer", { class: "note" }, "Runs are read oldest first. A secret is compared but not shown."),
  );
}

// ------------------------------------------------------------------- Live

async function pageLive(params) {
  const path = params.get("path");
  let pick = "";
  let tab = "stdout";
  const status = h("span", {});
  const now = h("div", { class: "sub" });
  const picker = h("select", { onchange: (e) => { pick = e.target.value; tick(); } });
  const tabs = h("div", { class: "tabs" });
  const body = h("div", {});
  let last = null;
  const tick = async () => {
    let v;
    try { v = await api("/api/live?" + qs({ path })); } catch (e) { now.textContent = String(e.message); return; }
    fill(status, pill(v.status, v.running ? "active" : "neutral"));
    if (v.steps.length) last = v.steps.find((s) => s.name === pick) || v.steps[0];
    fill(picker, v.steps.map((s) => h("option", { value: s.name, selected: last && s.name === last.name }, s.name)));
    picker.hidden = v.steps.length < 2;
    if (!last) {
      now.textContent = v.running ? "Waiting for a step to start…" : "This run is not running.";
      fill(body, h("p", {}, h("a", { href: recordLink(path) }, "Open the record")));
      return;
    }
    now.textContent = (v.steps.length ? "Now: " : "Last: ") + `${last.name} · on ${last.host} · ${last.elapsed}`;
    const names = ["stdout", "stderr"].concat(last.frame ? ["Browser"] : []);
    if (!names.includes(tab)) tab = "stdout";
    fill(tabs, names.map((t) => h("button", { class: t === tab ? "on" : "", onclick: () => { tab = t; tick(); } }, t)));
    if (tab === "Browser") {
      const src = "/api/frame?" + qs({ path: last.path, seq: last.seq, t: last.frame.at });
      const img = body.querySelector("img.frame");
      if (img) { if (img.dataset.src !== src) { img.src = src; img.dataset.src = src; } } else fill(body, h("img", { class: "frame", src, "data-src": src, alt: "The step's browser" }));
      const note = body.querySelector("p") || body.appendChild(h("p", { class: "muted" }));
      note.textContent = `Page: ${last.frame.url || "—"} · ${last.frame.ago} ago`;
    } else {
      const text = (tab === "stdout" ? last.stdout : last.stderr) || "(nothing yet)";
      let pre = body.querySelector("pre");
      if (!pre) { pre = h("pre", { class: "out" }); fill(body, pre); }
      const atEnd = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 20;
      pre.textContent = text;
      if (atEnd) pre.scrollTop = pre.scrollHeight;
    }
    if (!v.running) clearInterval(timer);
  };
  show(
    bar(h("span", {}, h("a", { href: recordLink(path) }, "← Record"), " / ", h("span", { class: "crumb" }, path + " · live")), status, picker),
    now, tabs, body,
    h("footer", { class: "note" }, "This follows the record as the run writes it, so it works for a run started anywhere that writes to this runs directory."),
  );
  await tick();
  every(1000, tick);
}

// -------------------------------------------------------------- Scenarios

async function pageScenarios() {
  const data = await api("/api/scenarios");
  if (!data.root) {
    show(bar(h("h1", {}, "Scenarios")), h("div", { class: "message" }, "No scenario root. Start the server with --scenario-root or TESTEASE_SCENARIO_ROOT set."));
    return;
  }
  const newName = h("input", { type: "text", placeholder: "new-scenario-name", autocomplete: "off", id: "new-name" });
  const status = h("div", {});
  const create = async (e) => {
    e.preventDefault();
    try {
      await post("/api/scenario-files", { name: newName.value.trim(), create: true });
      location.hash = "#/edit?" + qs({ name: newName.value.trim() });
    } catch (err) { fill(status, h("div", { class: "error" }, err.message)); }
  };
  show(
    bar(h("h1", {}, "Scenarios"), h("span", { class: "muted" }, `${data.scenarios.length} under ${data.root}`),
      me.can_start ? h("form", { class: "inline", onsubmit: create }, newName, h("button", { class: "primary", type: "submit" }, "New scenario")) : null),
    status,
    data.problem ? h("div", { class: "error" }, data.problem) : null,
    data.scenarios.length ? h("table", { class: "list" },
      h("thead", {}, h("tr", {}, ["Scenario", "Question", "Params"].map((t) => h("th", {}, t)))),
      h("tbody", {}, data.scenarios.map((s) => h("tr", { class: "link", onclick: () => { location.hash = "#/scenario?" + qs({ name: s.name }); } },
        h("td", { class: "id" }, s.name),
        h("td", {}, s.problem ? h("span", { class: "pill bad" }, s.problem) : firstPara(s.question)),
        h("td", {}, s.params.length))))) : h("div", { class: "message" }, "No scenarios here. Each one is a folder with a scenario.yaml in it."),
    h("footer", { class: "note" }, "Open a scenario to check it with doctor or run it."),
  );
}
const firstPara = (s) => (s || "").split(/\n\s*\n/)[0].replace(/\s+/g, " ");

async function pageScenario(params) {
  const name = params.get("name");
  const data = await api("/api/scenarios");
  const s = data.scenarios.find((x) => x.name === name);
  if (!s) throw new Error(`No scenario named ${name}`);
  const fields = {};
  const matrix = {};
  const form = h("form", { class: "run", onsubmit: (e) => e.preventDefault() });
  for (const p of s.params) {
    const input = h("input", { type: p.secret ? "password" : "text", placeholder: p.secret ? "secret: not shown" : (p.default ? "default " + p.default : "no default"), autocomplete: "off" });
    fields[p.name] = input;
    append(form, [h("label", { for: "p-" + p.name, class: "mono" }, p.name), Object.assign(input, { id: "p-" + p.name })]);
    if (p.axis || p.values) {
      const values = (p.values || "").split(",").map((v) => v.trim()).filter(Boolean);
      if (values.length) {
        const box = h("span", { class: "hint" }, "Sweep: ", values.map((v) => h("label", { class: "check", style: "margin-right:10px" },
          h("input", { type: "checkbox", value: v, onchange: () => { matrix[p.name] = [...box.querySelectorAll("input:checked")].map((c) => c.value).join(","); input.disabled = !!matrix[p.name]; } }), v)));
        append(form, [h("span", {}), box]);
      }
    }
  }
  const chosen = {};
  if (s.inputs.length) {
    const lib = await api("/api/inputs");
    for (const inp of s.inputs) {
      const uploads = lib.items.filter((it) => it.name === inp.name).concat(lib.items.filter((it) => it.name !== inp.name));
      const select = h("select", { id: "i-" + inp.name },
        h("option", { value: "" }, lib.library ? (uploads.length ? "choose an upload" : "nothing uploaded yet") : "no library on this server"),
        uploads.map((it) => h("option", { value: it.name + "@" + it.sha256 }, `${it.name} · ${it.filename} · ${shortSha(it.sha256)} · ${new Date(it.at).toLocaleDateString()}`)));
      // The newest upload of the same name is the likely choice.
      const same = uploads.find((it) => it.name === inp.name);
      if (same) select.value = same.name + "@" + same.sha256;
      chosen[inp.name] = select;
      append(form, [h("label", { for: "i-" + inp.name, class: "mono" }, "@" + inp.name), select]);
    }
    append(form, [h("span", {}), h("span", { class: "hint" }, "Inputs come from the library, fixed by SHA-256. ", h("a", { href: "#/inputs" }, "Upload one"), ".")]);
  }
  const target = h("input", { type: "text", placeholder: "the scenario's own", id: "target" });
  const keep = h("input", { type: "checkbox", id: "keep" });
  const extra = h("textarea", { id: "extra", placeholder: "--docker-context=remote" });
  append(form, [
    h("label", { for: "target" }, "Target"), target,
    h("label", { for: "keep" }, "Keep target"), h("span", {}, keep, " keep the target after the run, for a look"),
    h("label", { for: "extra" }, "More flags"), extra, h("span", { class: "hint" }, "One flag a line, passed exactly as typed."),
  ]);
  const status = h("div", {});
  const start = async (kind) => {
    const req = { kind, scenario: name, params: {}, matrix: {}, target: target.value, keep: keep.checked, extra: extra.value };
    for (const [k, el] of Object.entries(fields)) if (!el.disabled && el.value.trim()) req.params[k] = el.value;
    for (const [k, v] of Object.entries(matrix)) if (v) req.matrix[k] = v;
    const inputs = Object.entries(chosen).filter(([, el]) => el.value);
    if (inputs.length) req.inputs = Object.fromEntries(inputs.map(([k, el]) => [k, el.value]));
    try {
      const j = await post("/api/jobs", req);
      location.hash = "#/job?" + qs({ id: j.id });
    } catch (e) { fill(status, h("div", { class: "error" }, e.message)); }
  };
  show(
    bar(h("span", {}, h("a", { href: "#/scenarios" }, "← Scenarios"), " / ", h("span", { class: "crumb" }, name)),
      h("a", { class: "button", href: "#/edit?" + qs({ name }) }, me.can_start ? "Edit files" : "View files")),
    s.question ? h("p", { style: "white-space:pre-wrap;max-width:780px" }, s.question.trim()) : null,
    s.problem ? h("div", { class: "error" }, s.problem) : null,
    status, form,
    me.can_start ? h("div", { class: "actions" }, h("button", { onclick: () => start("doctor") }, "Check with doctor"), h("button", { class: "primary", onclick: () => start("run") }, "Run")) :
      h("div", { class: "message" }, "Only operators can start runs here. Ask to be named an operator in the server's auth file."),
    h("footer", { class: "note" }, "A run started here is the same command you would type, so its record is no different from one started at a terminal."),
  );
}

// ----------------------------------------------------------------- Inputs

const shortSha = (sha) => (sha || "").replace(/^sha256:/, "").slice(0, 12);
function byteSize(n) {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return (i ? n.toFixed(1) : n) + " " + units[i];
}

async function pageInputs() {
  const data = await api("/api/inputs");
  if (!data.library) {
    show(bar(h("h1", {}, "Inputs")), h("div", { class: "message" },
      "No input library. Start the server with --library s3://bucket/prefix and --aws-profile to keep installers, suites and other inputs in S3."));
    return;
  }
  const status = h("div", {});
  const name = h("input", { type: "text", id: "in-name", placeholder: "agent-msi", autocomplete: "off", pattern: "[a-z0-9][a-z0-9._-]*" });
  const file = h("input", { type: "file", id: "in-file", onchange: () => {
    if (!name.value && file.files[0]) name.value = file.files[0].name.toLowerCase().replace(/\.[^.]*$/, "").replace(/[^a-z0-9._-]+/g, "-").replace(/^[^a-z0-9]+/, "");
  } });
  const progress = h("progress", { max: 1, value: 0, hidden: true });
  const upload = () => {
    const f = file.files[0];
    if (!f) { fill(status, h("div", { class: "error" }, "Choose a file first.")); return; }
    const xhr = new XMLHttpRequest();
    xhr.open("POST", "/api/inputs?" + qs({ name: name.value.trim(), filename: f.name }));
    xhr.setRequestHeader("X-Testease", "1");
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    progress.hidden = false;
    xhr.upload.onprogress = (e) => { if (e.lengthComputable) progress.value = e.loaded / e.total; };
    xhr.onload = () => {
      progress.hidden = true;
      let body = {};
      try { body = JSON.parse(xhr.responseText); } catch { /* not JSON */ }
      if (xhr.status === 201) { pageInputs(); return; }
      fill(status, h("div", { class: "error" }, body.error || xhr.statusText || "Upload failed."));
    };
    xhr.onerror = () => { progress.hidden = true; fill(status, h("div", { class: "error" }, "Upload failed: the connection was lost.")); };
    fill(status, h("div", { class: "message" }, `Uploading ${f.name} (${byteSize(f.size)})…`));
    xhr.send(f);
  };
  const names = [...new Set(data.items.map((it) => it.name))];
  show(
    bar(h("h1", {}, "Inputs"), h("span", { class: "muted mono" }, data.library)),
    data.problem ? h("div", { class: "error" }, data.problem) : null,
    me.can_start ? h("form", { class: "run", onsubmit: (e) => { e.preventDefault(); upload(); } },
      h("label", { for: "in-file" }, "File"), file,
      h("label", { for: "in-name" }, "Name"), name,
      h("span", {}), h("span", { class: "hint" }, "A scenario's input of the same name picks the newest upload by default. Uploading again keeps the old one."),
      h("span", {}), h("span", {}, h("button", { class: "primary", type: "submit" }, "Upload"), " ", progress)) :
      h("div", { class: "message" }, "Only operators can upload inputs here."),
    status,
    data.items.length ? h("table", { class: "list" },
      h("thead", {}, h("tr", {}, ["Name", "File", "Size", "SHA-256", "Uploaded", me.sign_in ? "By" : null].filter(Boolean).map((t) => h("th", {}, t)))),
      h("tbody", {}, data.items.map((it, i) => h("tr", { class: i && data.items[i - 1].name === it.name ? "older" : "" },
        h("td", { class: "id" }, i && data.items[i - 1].name === it.name ? "" : it.name),
        h("td", {}, it.filename),
        h("td", {}, byteSize(it.size)),
        h("td", { class: "mono", title: it.object }, shortSha(it.sha256), it.git_commit ? h("span", { class: "muted" }, " · commit " + it.git_commit.slice(0, 10)) : null),
        h("td", {}, new Date(it.at).toLocaleString()),
        me.sign_in ? h("td", {}, it.by || "—") : null)))) : h("div", { class: "message" }, "Nothing uploaded yet."),
    h("footer", { class: "note" }, `${names.length} ${names.length === 1 ? "name" : "names"}, ${data.items.length} ${data.items.length === 1 ? "upload" : "uploads"}. Bytes are kept under their SHA-256, so the same file is stored once, and a run's record names the exact bytes it used.`),
  );
}

// ------------------------------------------------------------------- Edit

async function pageEdit(params) {
  const name = params.get("name");
  const files = await api("/api/scenario-files?" + qs({ name }));
  const history = await api("/api/scenario-history?" + qs({ name }));
  const want = params.get("path") || (files[0] && files[0].path);
  let current = files.find((f) => f.path === want) || { path: want || "", content: "", hash: "" };
  const editor = h("textarea", { class: "editor", spellcheck: "false", readOnly: !me.can_start || current.binary });
  editor.value = current.binary ? "This file is not text, or is too large to edit here." : current.content;
  const status = h("div", {});
  const dirty = () => editor.value !== (current.content || "");
  const save = async () => {
    try {
      await post("/api/scenario-files", { name, path: current.path, content: editor.value, base: current.hash || "" });
      location.hash = "#/edit?" + qs({ name, path: current.path, saved: Date.now() });
    } catch (e) { fill(status, h("div", { class: "error pre" }, e.message)); }
  };
  editor.addEventListener("keydown", (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === "s") { e.preventDefault(); if (me.can_start) save(); }
    if (e.key === "Tab") { e.preventDefault(); editor.setRangeText("  ", editor.selectionStart, editor.selectionEnd, "end"); }
  });
  const newPath = h("input", { type: "text", placeholder: "probes/new.sh", autocomplete: "off" });
  const mine = history.filter((c) => c.path === current.path);
  show(
    bar(h("span", {}, h("a", { href: "#/scenarios" }, "← Scenarios"), " / ", h("a", { href: "#/scenario?" + qs({ name }) }, name), " / ", h("span", { class: "crumb" }, current.path || "new file")),
      me.can_start && !current.binary ? h("button", { class: "primary", onclick: save }, "Save") : null),
    params.get("saved") ? h("div", { class: "message" }, `Saved ${current.path}. The scenario loads as a run would load it.`) : null,
    status,
    h("div", { class: "edit" },
      h("nav", { class: "files" },
        files.map((f) => h("a", { href: "#/edit?" + qs({ name, path: f.path }), class: f.path === current.path ? "on mono" : "mono" }, f.path)),
        me.can_start ? h("form", { onsubmit: (e) => { e.preventDefault(); if (newPath.value.trim()) location.hash = "#/edit?" + qs({ name, path: newPath.value.trim() }); } },
          newPath, h("button", { type: "submit" }, "Add file")) : null),
      h("div", {}, editor,
        h("p", { class: "hint" }, me.can_start ? "Saving checks the scenario the way a run loads it first, and keeps the version it replaced. Ctrl+S saves." : "Only operators can edit scenarios here."))),
    h("section", {}, h("h3", {}, "Versions of " + (current.path || "this file")),
      mine.length ? h("table", { class: "list" },
        h("thead", {}, h("tr", {}, ["Saved", me.sign_in ? "By" : null, "SHA-256", ""].filter((t) => t !== null).map((t) => h("th", {}, t)))),
        h("tbody", {}, mine.map((v) => h("tr", {},
          h("td", {}, new Date(v.at).toLocaleString()), me.sign_in ? h("td", {}, v.by || "—") : null,
          h("td", { class: "mono" }, v.sha256 ? shortSha(v.sha256) : "—"),
          h("td", {}, v.latest ? h("span", { class: "muted" }, "current") : me.can_start ? h("button", { class: "link", onclick: async () => {
            if (dirty() && !editor.dataset.warned) { editor.dataset.warned = "1"; fill(status, h("div", { class: "message" }, "You have unsaved changes. Click again to replace them with this version.")); return; }
            try {
              const got = await api("/api/scenario-version?" + qs({ name, path: v.path, id: v.id }));
              editor.value = got.content;
              fill(status, h("div", { class: "message" }, `Loaded the version saved ${new Date(v.at).toLocaleString()}. Save to make it current again.`));
            } catch (e) { fill(status, h("div", { class: "error" }, e.message)); }
          } }, "Load this version") : null))))) :
        h("p", { class: "muted" }, "No saved versions yet.")),
  );
  window.onbeforeunload = null;
}

// --------------------------------------------------------------- Activity

async function pageJobs() {
  const draw = async () => {
    const jobs = await api("/api/jobs");
    show(
      bar(h("h1", {}, "Activity"), h("span", { class: "muted" }, `${jobs.filter((j) => !j.done).length} running`)),
      jobs.length ? h("table", { class: "list" },
        h("thead", {}, h("tr", {}, ["What", "Started", me.sign_in ? "By" : null, "State", "Record"].filter(Boolean).map((t) => h("th", {}, t)))),
        h("tbody", {}, jobs.map((j) => h("tr", { class: "link", onclick: () => { location.hash = "#/job?" + qs({ id: j.id }); } },
          h("td", {}, j.title), h("td", {}, new Date(j.started).toLocaleTimeString()), me.sign_in ? h("td", {}, j.by || "—") : null, h("td", {}, jobPill(j)),
          h("td", { class: "id" }, j.record || "—"))))) : h("div", { class: "message" }, "Nothing started from here yet. Runs, doctors and judges started from these pages are listed while the server runs."),
    );
  };
  await draw();
  every(2000, draw);
}

function jobPill(j) {
  if (!j.done) return pill(j.stopping ? "stopping" : "running", "active");
  if (j.exit === 0) return pill(j.status || "done", "neutral");
  return pill((j.status || "exit") + " · exit " + j.exit, "bad");
}

async function pageJob(params) {
  const id = params.get("id");
  const draw = async () => {
    const j = await api("/api/jobs/" + encodeURIComponent(id));
    show(
      bar(h("span", {}, h("a", { href: "#/jobs" }, "← Activity"), " / ", h("b", {}, j.title)), jobPill(j),
        j.record ? h("a", { class: "button" + (j.done ? " primary" : ""), href: recordLink(j.record) }, "Open the record") : null,
        j.record && !j.done && j.kind === "run" ? h("a", { class: "button primary", href: "#/live?" + qs({ path: j.record }) }, "Watch live") : null,
        !j.done && (j.kind === "judge" ? me.can_judge : me.can_start) ? h("button", { onclick: async () => { await post(`/api/jobs/${encodeURIComponent(id)}/stop`); draw(); }, disabled: j.stopping }, "Stop") : null),
      h("div", { class: "sub mono" }, j.command),
      j.by ? h("div", { class: "sub" }, "Started by " + j.by) : null,
      j.steps.length ? h("table", { class: "list", style: "margin-bottom:12px" },
        h("thead", {}, h("tr", {}, ["Step", "Status", "rc", "Time"].map((t) => h("th", {}, t)))),
        h("tbody", {}, j.steps.map((s) => h("tr", {},
          h("td", {}, (s.Cell ? s.Cell + " · " : "") + `${s.Seq} · ${s.Label}`),
          h("td", {}, s.Running ? pill("running", "active") : pill(s.Status || "—", s.Status === "probe-fail" || s.Status === "infra-fail" ? "bad" : "neutral")),
          h("td", {}, s.RC == null ? "" : s.RC), h("td", {}, s.Seconds ? s.Seconds.toFixed(1) + " s" : ""))))) : null,
      h("pre", { class: "out" }, j.log || "(no output yet)"),
    );
    if (j.done) { clearInterval(timer); countRunning(); }
  };
  await draw();
  every(1000, draw);
}

// ------------------------------------------------------ Batches, campaigns

async function pageBatches() {
  const list = await api("/api/batches");
  show(
    bar(h("h1", {}, "Batches"), h("span", { class: "muted" }, `${list.length}`)),
    list.length ? list.map((b) => h("section", { style: "margin-bottom:16px" },
      h("h3", { class: "mono", style: "margin:4px 0" }, b.id, " ", pill(b.status), " ", pill(b.judged)),
      b.problem ? h("div", { class: "error" }, b.problem) : null,
      h("table", { class: "list" },
        h("thead", {}, h("tr", {}, ["Entry", "Scenario", "Status", "Verdict"].map((t) => h("th", {}, t)))),
        h("tbody", {}, b.test_rows.map((t) => h("tr", { class: t.path ? "link" : "", onclick: () => { if (t.path) location.hash = recordLink(t.path); } },
          h("td", {}, t.name), h("td", {}, t.scenario), h("td", {}, t.status), h("td", {}, t.verdict || "—"))))))) :
      h("div", { class: "message" }, "No batches. Start one with testease batch run."),
  );
}

async function pageCampaigns() {
  const list = await api("/api/campaigns");
  show(
    bar(h("h1", {}, "Campaigns"), h("span", { class: "muted" }, `${list.length}`)),
    list.length ? h("table", { class: "list" },
      h("thead", {}, h("tr", {}, ["Campaign", "Scenario", "Status", "Started", "Runs"].map((t) => h("th", {}, t)))),
      h("tbody", {}, list.map((c) => h("tr", {},
        h("td", { class: "id" }, c.name || c.id), h("td", {}, c.scenario), h("td", {}, c.problem ? pill(c.problem, "bad") : pill(c.status)),
        h("td", {}, c.started ? new Date(c.started).toLocaleString() : "—"),
        h("td", {}, c.runs.map((r) => h("a", { href: recordLink(r), class: "mono", style: "display:block" }, r))))))) :
      h("div", { class: "message" }, "No campaigns. Start one with testease campaign run."),
  );
}

// --------------------------------------------------------------- Settings

async function pageSettings() {
  const i = await api("/api/info");
  const row = (k, v) => [h("dt", {}, k), h("dd", {}, v || "—")];
  show(
    bar(h("h1", {}, "Settings")),
    h("dl", { class: "facts", style: "font-size:14px" },
      row("Runs directory", i.runs_dir), row("Scenario root", i.scenario_root), row("testease", i.testease), row("Version", i.version)),
    h("footer", { class: "note" }, "These come from the flags and TESTEASE_* variables testease serve was started with."),
  );
}

boot();
