// Sunlight web UI: a small single-page app on top of the /v1 API. No build
// step and no dependencies; the DOM is built with h(), never with HTML
// strings, because game names and descriptions come from outside.

const state = {
  session: null, // {csrf, addr, created_at}
  providers: [], // [{id, name, capabilities}]
  downloads: [],
  sessions: [],
  pendingPairings: 0,
  events: null,
  route: null,
  expanded: {}, // chip rows shown in full, by filter key
};

// ---------------------------------------------------------------------------
// Helpers

function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === "class") el.className = v;
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "value") el.value = v;
    else el.setAttribute(k, v === true ? "" : v);
  }
  append(el, children);
  return el;
}

function append(el, children) {
  for (const c of children.flat(Infinity)) {
    if (c === undefined || c === null || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}

// Icons: 24x24 stroke glyphs. "c:cx,cy,r" is a circle, "r:x,y,w,h,rx" a
// rectangle, anything else path data.
const icons = {
  library: ["r:3,3,7,7,1.5", "r:14,3,7,7,1.5", "r:14,14,7,7,1.5", "r:3,14,7,7,1.5"],
  providers: ["M12 2 2 7l10 5 10-5-10-5z", "m2 17 10 5 10-5", "m2 12 10 5 10-5"],
  activity: ["M22 12h-4l-3 9L9 3l-3 9H2"],
  devices: ["r:5,2,14,20,2.5", "M12 18h.01"],
  system: ["r:2,2,20,8,2", "r:2,14,20,8,2", "M6 6h.01", "M6 18h.01"],
  logs: ["m4 17 6-6-6-6", "M12 19h8"],
  settings: ["M21 4h-7", "M10 4H3", "M21 12h-9", "M8 12H3", "M21 20h-5", "M12 20H3", "M14 2v4", "M8 10v4", "M16 18v4"],
  logout: ["M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4", "m16 17 5-5-5-5", "M21 12H9"],
  search: ["c:11,11,7.5", "m21 21-4.3-4.3"],
  play: ["M7 4.5v15a1 1 0 0 0 1.5.86l12.5-7.5a1 1 0 0 0 0-1.72L8.5 3.64A1 1 0 0 0 7 4.5z"],
  stop: ["r:5,5,14,14,2.5"],
  plus: ["M5 12h14", "M12 5v14"],
  refresh: ["M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8", "M21 3v5h-5", "M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16", "M8 16H3v5"],
  monitor: ["M4 3h16a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z", "M8 21h8", "M12 17v4"],
  download: ["M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4", "m7 10 5 5 5-5", "M12 15V3"],
  trash: ["M3 6h18", "M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6", "M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"],
  edit: ["M17 3a2.85 2.85 0 1 1 4 4L7.5 20.5 2 22l1.5-5.5Z"],
  back: ["m12 19-7-7 7-7", "M19 12H5"],
  check: ["M20 6 9 17l-5-5"],
  x: ["M18 6 6 18", "m6 6 12 12"],
  info: ["c:12,12,10", "M12 16v-4", "M12 8h.01"],
  alert: ["c:12,12,10", "M12 8v4", "M12 16h.01"],
  external: ["M15 3h6v6", "M10 14 21 3", "M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"],
  copy: ["r:8,8,14,14,2", "M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"],
  gamepad: ["r:2,6,20,12,4", "M6 12h4", "M8 10v4", "M15 13h.01", "M18 11h.01"],
  clock: ["c:12,12,10", "M12 6v6l4 2"],
  disk: ["M22 12H2", "M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z", "M6 16h.01", "M10 16h.01"],
  key: ["c:7.5,15.5,5.5", "m21 2-9.6 9.6", "m15.5 7.5 3 3L22 7l-3-3"],
  lock: ["r:3,11,18,11,2", "M7 11V7a5 5 0 0 1 10 0v4"],
  sparkles: ["M12 3l1.9 5.8L20 11l-6.1 2.2L12 19l-1.9-5.8L4 11l6.1-2.2z", "M19 3v4", "M21 5h-4"],
  folder: ["M20 20a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-7.9a2 2 0 0 1-1.69-.9L9.6 3.9A2 2 0 0 0 7.93 3H4a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2Z"],
  steam: ["c:12,12,10", "c:15,9,2.5", "c:8.5,15.5,2", "m10.3 14.6 2.7-3.9"],
  terminal: ["r:2,3,20,18,2", "m7 9 3 3-3 3", "M13 15h4"],
  hidden: ["M9.88 9.88a3 3 0 1 0 4.24 4.24", "M10.73 5.08A10.43 10.43 0 0 1 12 5c7 0 10 7 10 7a13.16 13.16 0 0 1-1.67 2.68", "M6.61 6.61A13.53 13.53 0 0 0 2 12s3 7 10 7a9.74 9.74 0 0 0 5.39-1.61", "M2 2l20 20"],
  pause: ["r:6,4,4,16,1", "r:14,4,4,16,1"],
  globe: ["c:12,12,10", "M2 12h20", "M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z"],
  image: ["r:3,3,18,18,2", "c:9,9,2", "m21 15-3.09-3.09a2 2 0 0 0-2.82 0L6 21"],
  link: ["M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71", "M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"],
};

const SVG = "http://www.w3.org/2000/svg";
function icon(name, cls = "") {
  const svg = document.createElementNS(SVG, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("class", `icon ${cls}`.trim());
  svg.setAttribute("aria-hidden", "true");
  for (const d of icons[name] || []) {
    let el;
    if (d.startsWith("c:")) {
      const [cx, cy, r] = d.slice(2).split(",");
      el = document.createElementNS(SVG, "circle");
      el.setAttribute("cx", cx); el.setAttribute("cy", cy); el.setAttribute("r", r);
    } else if (d.startsWith("r:")) {
      const [x, y, w, hh, rx] = d.slice(2).split(",");
      el = document.createElementNS(SVG, "rect");
      el.setAttribute("x", x); el.setAttribute("y", y); el.setAttribute("width", w); el.setAttribute("height", hh);
      if (rx) el.setAttribute("rx", rx);
    } else {
      el = document.createElementNS(SVG, "path");
      el.setAttribute("d", d);
    }
    svg.append(el);
  }
  return svg;
}

function empty(iconName, ...text) {
  return h("div", { class: "empty" }, icon(iconName), h("div", {}, ...text));
}

// tableIn wraps a table in a flush panel that scrolls sideways when narrow.
function tableIn(headers, rows) {
  return h("div", { class: "panel flush" }, h("div", { class: "table-wrap" },
    h("table", {}, h("thead", {}, h("tr", {}, headers.map((t) => h("th", {}, t)))), h("tbody", {}, rows))));
}

function clear(el) {
  while (el.firstChild) el.removeChild(el.firstChild);
  return el;
}

function bar(percent, cls = "progress") {
  const span = h("span");
  span.style.width = `${Math.max(0, Math.min(100, percent || 0)).toFixed(1)}%`;
  return h("div", { class: cls }, span);
}

function bytes(n) {
  if (!n) return "0 B";
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1000 && i < u.length - 1) { n /= 1000; i++; }  // decimal, as Sunlight's texts and Apple platforms
  return `${n.toFixed(n < 10 && i > 0 ? 1 : 0)} ${u[i]}`;
}

function duration(sec) {
  if (!sec) return "";
  const hrs = Math.floor(sec / 3600), min = Math.floor((sec % 3600) / 60), s = Math.floor(sec % 60);
  if (hrs) return `${hrs} h ${min} min`;
  if (min) return `${min} min ${s} s`;
  return `${s} s`;
}

function ago(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (isNaN(d)) return "";
  const s = (Date.now() - d.getTime()) / 1000;
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  return d.toLocaleDateString();
}

const stateLabels = {
  not_installed: "Not installed", installed: "Installed", install_requested: "Install requested",
  queued: "Queued", downloading: "Downloading", paused: "Paused", update_required: "Update required",
  uninstalling: "Uninstalling",
};

function toast(message, kind = "") {
  let box = document.querySelector(".toasts");
  if (!box) { box = h("div", { class: "toasts", role: "status" }); document.body.append(box); }
  const t = h("div", { class: `toast ${kind}` }, icon(kind === "error" ? "alert" : kind === "ok" ? "check" : "info"), h("div", {}, message));
  box.append(t);
  setTimeout(() => t.remove(), kind === "error" ? 8000 : 5000);
}

class APIError extends Error {
  constructor(status, code, message) { super(message); this.status = status; this.code = code; }
}

async function api(method, path, body) {
  const headers = { Accept: "application/json" };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET" && state.session) headers["X-Sunlight-CSRF"] = state.session.csrf;
  const resp = await fetch(path, {
    method, headers, credentials: "same-origin",
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (resp.status === 204) return null;
  let data = null;
  try { data = await resp.json(); } catch { /* empty body */ }
  if (!resp.ok) {
    const err = data && data.error ? data.error : { code: "http", message: `HTTP ${resp.status}` };
    if (resp.status === 401 && !path.startsWith("/v1/web/login")) {
      showLogin();
    }
    throw new APIError(resp.status, err.code, err.message);
  }
  return data;
}

async function act(button, fn, okMessage) {
  if (button) button.disabled = true;
  try {
    const r = await fn();
    if (okMessage) toast(typeof okMessage === "function" ? okMessage(r) : okMessage, "ok");
    return r;
  } catch (e) {
    toast(e.message, "error");
  } finally {
    if (button) button.disabled = false;
  }
}

// ---------------------------------------------------------------------------
// Login and shell

function showLogin(message) {
  state.session = null;
  if (state.events) { state.events.close(); state.events = null; }
  const app = clear(document.getElementById("app"));
  const err = h("div", { class: "error" }, message || "");
  const pw = h("input", { type: "password", placeholder: "Password", autocomplete: "current-password", required: true, autofocus: true });
  const btn = h("button", { class: "btn primary", type: "submit" }, "Log in");
  const form = h("form", {
    class: "login panel",
    onsubmit: async (e) => {
      e.preventDefault();
      btn.disabled = true;
      err.textContent = "";
      try {
        state.session = await api("POST", "/v1/web/login", { password: pw.value });
        start();
      } catch (ex) {
        err.textContent = ex.message;
        btn.disabled = false;
        pw.select();
      }
    },
  },
  h("img", { src: "/assets/icon.svg", alt: "" }),
  h("div", {}, h("h1", {}, "Sunlight"), h("p", { class: "muted small" }, "Your game library, streamed.")),
  pw, err, btn,
  h("p", { class: "muted small" }, "The password was printed in the logs on the first start; ",
    h("span", { class: "mono" }, "sunlight web reset-password"), " on the PC sets a new one."));
  app.append(h("div", { class: "login-wrap" }, form));
  pw.focus();
}

const navItems = [
  ["library", "Library"],
  ["providers", "Providers"],
  ["activity", "Activity"],
  ["devices", "Devices"],
  ["system", "System"],
  ["logs", "Logs"],
  ["settings", "Settings"],
];

function renderShell() {
  const app = clear(document.getElementById("app"));
  const nav = h("nav", { class: "nav" }, navItems.map(([id, label]) =>
    h("a", { href: `#/${id}`, "data-nav": id }, icon(id), h("span", { class: "label" }, label), h("span", { class: "count hidden", "data-count": id }))));
  const logout = h("button", { class: "btn link", title: "Log out", onclick: async () => {
    await api("POST", "/v1/web/logout").catch(() => {});
    showLogin();
  } }, icon("logout"), h("span", { class: "label" }, "Log out"));
  app.append(h("div", { class: "shell" },
    h("aside", { class: "sidebar" },
      h("a", { class: "brand", href: "#/library" }, h("img", { src: "/assets/icon.svg", alt: "" }),
        h("div", {}, h("div", { class: "name" }, "Sunlight"),
          h("div", { class: "server", id: "server-line" }, h("span", { class: "status-dot wait", id: "live-dot" }), h("span", { id: "server-name" }, "Connecting…")))),
      nav, h("div", { class: "grow" }), h("div", { class: "foot" }, logout)),
    h("main", { class: "main", id: "view" })));
  updateCounts();
  api("GET", "/v1/info").then((info) => {
    const el = document.getElementById("server-name");
    if (el) { el.textContent = info.name; el.parentElement.title = `${info.name}: live updates`; }
  }).catch(() => {});
}

function setLive(status) {
  const dot = document.getElementById("live-dot");
  if (dot) dot.className = `status-dot ${status}`;
}

function updateCounts() {
  const set = (id, n) => {
    const el = document.querySelector(`[data-count="${id}"]`);
    if (!el) return;
    el.textContent = n;
    el.classList.toggle("hidden", !n);
  };
  set("activity", state.downloads.length + state.sessions.length);
  set("devices", state.pendingPairings);
}

async function start() {
  try {
    if (!state.session) state.session = await api("GET", "/v1/web/session");
  } catch {
    return; // api() showed the login page
  }
  renderShell();
  try {
    state.providers = (await api("GET", "/v1/providers")).providers;
  } catch (e) { toast(e.message, "error"); }
  connectEvents();
  refreshPairings();
  route();
}

async function refreshPairings() {
  try {
    const r = await api("GET", "/v1/manage/pairings");
    state.pendingPairings = r.pairings.filter((p) => !p.approved).length;
    updateCounts();
  } catch { /* ignore */ }
}

// ---------------------------------------------------------------------------
// Live events

let refreshTimer = null;
function scheduleRefresh(kinds, delay = 600) {
  if (!state.route || !kinds.includes(state.route.name)) return;
  clearTimeout(refreshTimer);
  refreshTimer = setTimeout(() => route(true), delay);
}

function connectEvents() {
  if (state.events) state.events.close();
  const es = new EventSource("/v1/events?lang=en"); // the UI is in English
  state.events = es;
  es.addEventListener("snapshot", (e) => {
    const d = JSON.parse(e.data).data || {};
    state.downloads = d.downloads || [];
    state.sessions = d.sessions || [];
    updateCounts();
  });
  const upsertDownload = (d) => {
    const i = state.downloads.findIndex((x) => x.provider === d.provider && x.id === d.id);
    if (i >= 0) state.downloads[i] = d; else state.downloads.push(d);
  };
  const dropDownload = (ref) => {
    state.downloads = state.downloads.filter((x) => !(x.provider === ref.provider && x.id === ref.id));
  };
  const on = (type, fn) => es.addEventListener(type, (e) => fn(JSON.parse(e.data).data));
  on("download.progress", (d) => { upsertDownload(d); updateCounts(); updateProgress(d); scheduleRefresh(["activity"], 1500); });
  on("install.requested", (d) => { upsertDownload(d); updateCounts(); scheduleRefresh(["activity", "library", "game"]); });
  on("install.attention", (d) => { upsertDownload(d); toast(`${d.name}: ${d.hint}`); scheduleRefresh(["activity"]); });
  on("download.state", () => scheduleRefresh(["activity", "library", "game"]));
  on("install.finished", (r) => { dropDownload(r); updateCounts(); toast(`${r.name} is installed`, "ok"); scheduleRefresh(["activity", "library", "game"]); });
  on("uninstall.finished", (r) => { dropDownload(r); updateCounts(); toast(`${r.name} was uninstalled`); scheduleRefresh(["activity", "library", "game"]); });
  on("install.expired", (r) => { dropDownload(r); updateCounts(); toast(`${r.name}: Steam never reacted to the install request`, "error"); });
  on("library.changed", () => scheduleRefresh(["library", "game", "system"], 1500));
  on("artwork.updated", () => scheduleRefresh(["library"], 3000));
  on("metadata.updated", () => scheduleRefresh(["library"], 3000));
  on("pairing.requested", (p) => { toast(`Pairing request from ${p.name}`); refreshPairings(); scheduleRefresh(["devices"], 100); });
  const sessionEvent = (s) => {
    state.sessions = state.sessions.filter((x) => x.id !== s.id);
    if (!s.ended_at) state.sessions.push(s);
    updateCounts();
    scheduleRefresh(["activity", "library", "game"], 300);
  };
  on("game.starting", sessionEvent);
  on("game.started", (s) => { sessionEvent(s); toast(`${s.name} started`, "ok"); });
  on("game.stopping", sessionEvent);
  on("game.stopped", (s) => {
    sessionEvent(s);
    toast(s.end_reason === "failed" ? `${s.name} failed: ${s.error}` : `${s.name} ended`, s.end_reason === "failed" ? "error" : "");
  });
  on("game.launch_requested", (p) => toast(`${p.name} is waiting for Sunshine`));
  on("sunshine.status", () => scheduleRefresh(["system"], 300));
  on("sunshine.restarted", (r) => { toast(r.ok ? "Sunshine restarted" : `Sunshine restart failed: ${r.error}`, r.ok ? "ok" : "error"); scheduleRefresh(["system"], 300); });
  es.onopen = () => setLive("on");
  es.onerror = () => {
    setLive(es.readyState === EventSource.CLOSED ? "off" : "wait");
    if (es.readyState === EventSource.CLOSED) setTimeout(() => state.session && connectEvents(), 3000);
  };
}

// Update progress bars in place, without re-rendering.
function updateProgress(d) {
  for (const el of document.querySelectorAll(`[data-progress="${CSS.escape(d.provider + "/" + d.id)}"]`)) {
    const span = el.querySelector("span");
    if (span) span.style.width = `${(d.progress.percent || 0).toFixed(1)}%`;
  }
}

// ---------------------------------------------------------------------------
// Router

function parseHash() {
  const raw = location.hash.replace(/^#\/?/, "") || "library";
  const [path, query] = raw.split("?");
  const parts = path.split("/").map(decodeURIComponent);
  return { name: parts[0], parts: parts.slice(1), query: new URLSearchParams(query || "") };
}

let routeSeq = 0;
async function route(soft = false) {
  if (!state.session) return;
  const r = parseHash();
  state.route = r;
  for (const a of document.querySelectorAll("[data-nav]")) {
    const section = { game: "library", edit: "library", media: "library", ready: "library", provider: "providers" }[r.name] || r.name;
    a.classList.toggle("active", a.dataset.nav === section);
  }
  const view = document.getElementById("view");
  if (!view) return;
  const views = { library: viewLibrary, game: viewGame, edit: viewGameEdit, media: viewMedia, ready: viewReady, providers: viewProviders, provider: viewProviderEdit,
    activity: viewActivity, devices: viewDevices, system: viewSystem, logs: viewLogs, settings: viewSettings };
  const fn = views[r.name] || viewLibrary;
  const seq = ++routeSeq;
  const scrollY = window.scrollY;
  try {
    const content = await fn(r);
    if (seq !== routeSeq) return; // a newer navigation won
    const active = document.activeElement;
    const keep = soft && active && active.id ? active.id : null;
    const sel = keep && active.selectionStart;
    clear(view).append(content);
    placeSunshineBanner();
    if (!soft) refreshSunshineApp();
    const af = !soft && view.querySelector("[data-autofocus]");
    if (af) af.focus();
    if (soft) {
      window.scrollTo(0, scrollY);
      if (keep) {
        const el = document.getElementById(keep);
        if (el) { el.focus(); if (sel !== null && el.setSelectionRange) el.setSelectionRange(sel, sel); }
      }
    } else {
      window.scrollTo(0, 0);
    }
  } catch (e) {
    if (e.status === 401) return;
    clear(view).append(empty("alert", e.message));
  }
}

window.addEventListener("hashchange", () => route());

// ---------------------------------------------------------------------------
// Sunshine app: Moonshine starts every game by streaming one Sunshine app
// whose command is `sunlight launch`. Without it nothing can start, so every
// page says so and offers to add it.

const sunshineApp = { check: null, added: null };

async function refreshSunshineApp() {
  if (!state.session) return;
  try { sunshineApp.check = await api("GET", "/v1/manage/sunshine/app"); } catch { return; }
  placeSunshineBanner();
}
window.addEventListener("focus", () => refreshSunshineApp());

function placeSunshineBanner() {
  const view = document.getElementById("view");
  if (!view) return;
  for (const old of view.querySelectorAll(":scope > .sunshine-banner")) old.remove();
  const b = sunshineBanner();
  if (b) view.prepend(b);
}

function sunshineBanner() {
  const c = sunshineApp.check;
  const mono = (t) => h("span", { class: "mono" }, t);
  if (sunshineApp.added) {
    const a = sunshineApp.added;
    return h("div", { class: "panel sunshine-banner info", role: "status" },
      h("div", { class: "head" }, icon("check"), h("strong", {}, `The “${a.check.name}” app is in Sunshine's app list again`),
        h("button", { class: "btn small ghost icon-only", title: "Dismiss", "aria-label": "Dismiss", onclick: () => { sunshineApp.added = null; placeSunshineBanner(); } }, icon("x"))),
      h("p", {}, "Sunshine reads its app list when it starts: ", h("strong", {}, "restart Sunshine"),
        " (with no stream running), or save any app in Sunshine's web UI, before launching a game. Until then Moonlight and Moonshine still do not see it."),
      h("p", { class: "small muted" }, "Written to ", mono(a.check.file), a.backup ? [", previous file kept as ", mono(a.backup)] : null, "."));
  }
  if (!c || (c.status !== "missing" && c.status !== "wrong_command")) return null;
  const e = c.expected;
  const missing = c.status === "missing";
  const add = h("button", { class: "btn primary", onclick: async (ev) => {
    const res = await act(ev.currentTarget, () => api("POST", "/v1/manage/sunshine/app"));
    if (!res) return;
    sunshineApp.check = res.check;
    sunshineApp.added = res;
    placeSunshineBanner();
  } }, icon("plus"), missing ? `Add the “${c.name}” app to Sunshine` : `Fix the “${c.name}” app in Sunshine`);
  const entry = JSON.stringify(e, null, 2);
  const row = (k, v) => [h("dt", {}, k), h("dd", {}, v)];
  return h("div", { class: "panel sunshine-banner", role: "alert" },
    h("div", { class: "head" }, icon("alert"), h("strong", {}, missing
      ? `Games cannot start: Sunshine has no “${c.name}” app`
      : `Games cannot start: the “${c.name}” app in Sunshine runs another command`)),
    h("p", {}, "Moonshine starts every game the same way: it queues the game here, then streams the Sunshine app ",
      h("strong", {}, `“${c.name}”`), ", whose command ", mono(e.cmd), " starts the queued game. ",
      missing ? "That app is no longer in Sunshine's app list, so a stream has nothing to start: every launch waits, then fails."
        : ["Its command is ", mono(c.command || "(empty)"), ", which does not start the queued game: every launch waits, then fails."]),
    c.other_name ? h("p", { class: "small" }, "The app ", h("strong", {}, `“${c.other_name}”`), " runs ", mono("sunlight launch"),
      `: it was probably renamed. Moonshine looks for “${c.name}” (the --sunshine-app setting).`) : null,
    h("div", { class: "row" }, c.writable ? add : h("span", { class: "small warn" }, icon("alert"), " Sunlight cannot write ", mono(c.file), ": add the app by hand.")),
    h("details", { class: "small" },
      h("summary", {}, "Add it by hand in Sunshine's web UI (Applications › Add new)"),
      h("div", { class: "stack tight" },
        h("dl", { class: "kv small" },
          row("Application name", mono(e.name)),
          row("Command", mono(e.cmd)),
          row("Command preparations", ["Do: empty, Undo: ", mono(e["prep-cmd"][0].undo)]),
          row("Auto-detach", "off (“continue streaming if the application exits quickly” unchecked)"),
          row("Exit timeout", mono(`${e["exit-timeout"]} s`))),
        h("p", { class: "muted" }, "Or add this entry to the apps list of ", mono(c.file), ", then restart Sunshine:"),
        h("pre", { class: "mono code" }, entry),
        h("div", { class: "row" }, h("button", { class: "btn small", type: "button", onclick: () => navigator.clipboard.writeText(entry).then(() => toast("Copied", "ok"), () => toast("Copy failed", "error")) }, icon("copy"), "Copy the entry")))));
}

function providerOf(id) {
  return state.providers.find((p) => p.id === id) || { id, name: id, capabilities: {} };
}

// ---------------------------------------------------------------------------
// Library

function setQuery(params) {
  const q = params.toString();
  location.hash = `#/library${q ? "?" + q : ""}`;
}

async function viewLibrary(r) {
  const q = r.query;
  const filter = new URLSearchParams();
  for (const k of ["provider", "installed", "q"]) if (q.get(k)) filter.set(k, q.get(k));
  for (const c of q.getAll("category")) filter.append("category", c);
  for (const t of q.getAll("tag")) filter.append("tag", t);
  const [gamesResp, facets] = await Promise.all([
    api("GET", `/v1/games?${filter}`),
    api("GET", `/v1/categories?${new URLSearchParams([...filter].filter(([k]) => k === "provider" || k === "installed"))}`),
  ]);
  const games = gamesResp.games;

  const toggle = (key, value) => {
    const p = new URLSearchParams(q);
    const values = p.getAll(key);
    p.delete(key);
    const next = values.includes(value) ? values.filter((v) => v !== value) : [...values, value];
    for (const v of next) p.append(key, v);
    setQuery(p);
  };
  const setOne = (key, value) => {
    const p = new URLSearchParams(q);
    if (value) p.set(key, value); else p.delete(key);
    setQuery(p);
  };

  let searchTimer;
  const searchInput = h("input", {
    type: "search", id: "library-search", placeholder: "Search games", value: q.get("q") || "", "aria-label": "Search games",
    oninput: (e) => { clearTimeout(searchTimer); searchTimer = setTimeout(() => setOne("q", e.target.value.trim()), 300); },
  });
  const search = h("label", { class: "search" }, icon("search"), searchInput);
  const providerSelect = state.providers.length > 1
    ? h("select", { onchange: (e) => setOne("provider", e.target.value), "aria-label": "Provider" },
      h("option", { value: "" }, "All providers"),
      state.providers.map((p) => h("option", { value: p.id, selected: q.get("provider") === p.id }, p.name)))
    : null;
  const installed = q.get("installed") || "";
  const seg = h("div", { class: "seg", role: "group", "aria-label": "Installed" },
    [["", "All"], ["true", "Installed"], ["false", "Not installed"]].map(([v, label]) =>
      h("button", { type: "button", class: installed === v ? "on" : "", "aria-pressed": String(installed === v), onclick: () => setOne("installed", v) }, label)));
  const refresh = h("button", { class: "btn icon-only", title: "Rescan the libraries and query the owned games again", "aria-label": "Refresh", onclick: (e) =>
    act(e.currentTarget, async () => { await api("GET", "/v1/games?refresh=true"); route(true); }, "Library refreshed") }, icon("refresh"));
  const add = state.providers.some((p) => p.id === "custom")
    ? h("a", { class: "btn primary", href: "#/edit/custom/new", title: "Add a game by hand: a name and the command that starts it" }, icon("plus"), "Add game")
    : null;

  const chipRow = (label, key, counts, limit) => {
    const selected = q.getAll(key);
    const all = state.expanded[key] || counts.length <= limit + 2;
    const shown = all ? counts.slice() : counts.slice(0, limit);
    for (const s of selected) if (!shown.find((c) => c.name.toLowerCase() === s.toLowerCase())) shown.push({ name: s, count: 0 });
    if (!shown.length) return null;
    const more = counts.length > limit + 2
      ? h("button", { class: "chip more", onclick: () => { state.expanded[key] = !state.expanded[key]; route(true); } },
        state.expanded[key] ? "Show less" : `+${counts.length - limit} more`)
      : null;
    return h("div", { class: "row-label" },
      h("div", { class: "chips-label" }, label),
      h("div", { class: "chips" }, shown.map((c) => {
        const on = selected.some((s) => s.toLowerCase() === c.name.toLowerCase());
        return h("button", { class: `chip${on ? " on" : ""}`, onclick: () => toggle(key, c.name), "aria-pressed": String(on) },
          on ? icon("check") : null, c.name, c.count ? h("span", { class: "n" }, c.count) : null);
      }), more));
  };
  const rows = [chipRow("Categories", "category", facets.categories, 10), chipRow("Tags", "tag", facets.tags, 10)].filter(Boolean);
  const filters = rows.length ? h("div", { class: "filters" }, rows) : null;

  // Recently played, only on the unfiltered library.
  const unfiltered = ![...q.keys()].length;
  const recent = unfiltered ? games.filter((g) => g.last_played && g.installed)
    .sort((a, b) => new Date(b.last_played) - new Date(a.last_played)).slice(0, 6) : [];

  const grid = games.length
    ? h("div", { class: "library" }, games.map(gameCard))
    : empty("gamepad", unfiltered ? "No game yet." : "No game matches these filters.");

  const installedCount = games.filter((g) => g.installed).length;
  return h("div", { class: "page" },
    h("div", { class: "page-head" },
      h("div", {}, h("h1", {}, "Library"),
        h("div", { class: "sub" }, `${games.length} game${games.length === 1 ? "" : "s"}`, unfiltered && installedCount !== games.length ? ` · ${installedCount} installed` : "")),
      h("div", { class: "actions" }, refresh, add)),
    recent.length >= 2 ? [h("h2", {}, icon("clock"), "Recently played"), h("div", { class: "recent" }, recent.map(recentCard)), h("h2", {}, "All games")] : null,
    h("div", { class: "toolbar" }, search, seg, providerSelect),
    filters,
    grid);
}

function recentCard(g) {
  const art = g.artwork && (g.artwork.header || g.artwork.hero);
  const card = h("a", { class: "recent-card", href: `#/game/${encodeURIComponent(g.provider)}/${encodeURIComponent(g.id)}` });
  if (art) {
    const img = h("img", { src: art, alt: "", loading: "lazy", referrerpolicy: "no-referrer" });
    img.addEventListener("error", () => img.replaceWith(h("div", { class: "fallback" }, g.name)));
    card.append(img);
  } else {
    card.append(h("div", { class: "fallback" }, g.name));
  }
  card.append(h("div", { class: "info" }, h("strong", {}, g.name),
    h("span", {}, g.running ? "Running now" : ago(g.last_played), g.playtime_minutes ? ` · ${duration(g.playtime_minutes * 60)} played` : "")));
  return card;
}

function gameCard(g) {
  const dl = state.downloads.find((d) => d.provider === g.provider && d.id === g.id);
  const progress = dl ? dl.progress : g.progress;
  const cover = h("div", { class: "cover" });
  const fallback = h("div", { class: "fallback" }, icon("gamepad"), g.name);
  if (g.artwork && g.artwork.portrait) {
    const img = h("img", { src: g.artwork.portrait, alt: "", loading: "lazy", referrerpolicy: "no-referrer" });
    img.addEventListener("error", () => { img.remove(); cover.prepend(fallback); });
    cover.append(img);
  } else {
    cover.append(fallback);
  }
  if (g.running) cover.append(h("span", { class: "badge running" }, "Running"));
  else if (g.state && g.state !== "installed" && g.state !== "not_installed") cover.append(h("span", { class: "badge" }, stateLabels[g.state] || g.state));
  if (progress && g.state !== "installed") {
    const b = bar(progress.percent, "bar");
    b.setAttribute("data-progress", `${g.provider}/${g.id}`);
    cover.append(b);
  }
  const multi = state.providers.length > 1;
  return h("a", { class: `card${g.installed ? "" : " uninstalled"}`, href: `#/game/${encodeURIComponent(g.provider)}/${encodeURIComponent(g.id)}` },
    cover,
    h("div", { class: "title", title: g.name }, g.name),
    h("div", { class: "sub" }, [multi ? providerOf(g.provider).name : null, g.installed ? (g.size_on_disk ? bytes(g.size_on_disk) : "Installed") : "Not installed"].filter(Boolean).join(" · ")));
}

// ---------------------------------------------------------------------------
// Game page

async function viewGame(r) {
  const [providerID, id] = r.parts;
  const lang = (navigator.language || "en").split("-")[0];
  const g = await api("GET", `/v1/games/${encodeURIComponent(providerID)}/${encodeURIComponent(id)}?lang=${encodeURIComponent(lang)}`);
  const p = providerOf(g.provider);
  const caps = p.capabilities || {};
  const d = g.details || {};
  const dl = state.downloads.find((x) => x.provider === g.provider && x.id === g.id);
  const base = `/v1/games/${encodeURIComponent(g.provider)}/${encodeURIComponent(g.id)}`;

  const actions = h("div", { class: "actions" });
  if (caps.launch && g.installed && !g.running) {
    actions.append(h("button", { class: "btn primary large", onclick: (e) => act(e.currentTarget, () => api("POST", `${base}/launch`),
      (res) => {
        if (res.sunshine_app_status) { refreshSunshineApp(); return `${g.name} is queued, but Sunshine has no working “${res.sunshine_app}” app: it cannot start (see the banner)`; }
        return `${g.name} is queued: start the “${res.sunshine_app}” app in Moonshine or Moonlight within 2 minutes`;
      }) }, icon("play", "fill"), "Launch"));
  }
  if (caps.stop && g.running) {
    actions.append(h("button", { class: "btn danger solid large", onclick: (e) => act(e.currentTarget, () => api("POST", `${base}/stop`), `Stopping ${g.name}`) }, icon("stop", "fill"), "Stop"));
  }
  if (caps.install && !g.installed && !dl) {
    actions.append(h("button", { class: "btn primary large", onclick: (e) => act(e.currentTarget, () => api("POST", `${base}/install`), `Install of ${g.name} requested`) }, icon("download"), "Install"));
  }
  const secondary = [];
  if (state.session) {
    secondary.push(h("a", { class: "btn large", href: `#/media/${encodeURIComponent(g.provider)}/${encodeURIComponent(g.id)}`,
      title: "Choose the artwork among what SteamGridDB, IGDB and the provider offer, and the games they come from" }, icon("image"), "Artwork"));
    if (caps.launch) {
      secondary.push(h("a", { class: "btn large", href: `#/ready/${encodeURIComponent(g.provider)}/${encodeURIComponent(g.id)}`,
        title: "How Sunlight knows the game is on screen after a launch: full screen window, title, reference image, log line or command" }, icon("clock"), "Ready detection"));
    }
  }
  if (caps.edit) {
    // A game found by a folder scan has a library; it can be hidden, and
    // edited through an entry that overrides what the scan found.
    const scanned = Boolean(g.library);
    secondary.push(h("a", { class: "btn large", href: `#/edit/${encodeURIComponent(g.provider)}/${encodeURIComponent(g.id)}`,
      title: scanned ? "Override the name, artwork, labels or command of this scanned game" : "Change this game" }, icon("edit"), "Edit"));
    secondary.push(h("button", { class: "btn danger large icon-only", title: scanned ? "Hide" : "Remove", "aria-label": scanned ? "Hide" : "Remove", onclick: async (e) => {
      const what = scanned ? `Hide ${g.name}? The file stays on disk; remove its id from "hidden" in the provider definition to show it again.` : `Remove ${g.name} from ${p.name}?`;
      if (!window.confirm(what)) return;
      const ok = await act(e.currentTarget, () => api("DELETE", `/v1/manage/providers/${encodeURIComponent(g.provider)}/games/${encodeURIComponent(g.id)}`).then(() => true),
        scanned ? `${g.name} hidden` : `${g.name} removed`);
      if (ok) location.hash = "#/library";
    } }, icon(scanned ? "hidden" : "trash")));
  }
  if (caps.install && g.installed && !g.running) {
    secondary.push(h("button", { class: "btn danger large", onclick: (e) => {
      if (!window.confirm(`Uninstall ${g.name}? Steam may ask for a confirmation on the PC.`)) return;
      act(e.currentTarget, () => api("POST", `${base}/uninstall`), `Uninstall of ${g.name} requested`);
    } }, icon("trash"), "Uninstall"));
  }
  append(actions, secondary);

  const heroImg = g.artwork && (g.artwork.hero || g.artwork.header);
  const hero = h("div", { class: "hero" });
  let ambient = null;
  if (heroImg) {
    const img = h("img", { class: "bg", src: heroImg, alt: "", referrerpolicy: "no-referrer" });
    img.addEventListener("error", () => img.remove());
    hero.append(img);
    const amb = h("img", { src: heroImg, alt: "", referrerpolicy: "no-referrer" });
    amb.addEventListener("error", () => amb.remove());
    ambient = h("div", { class: "ambient", "aria-hidden": "true" }, amb);
  }
  const title = g.artwork && g.artwork.logo
    ? (() => { const l = h("img", { class: "logo", src: g.artwork.logo, alt: g.name, referrerpolicy: "no-referrer" });
      l.addEventListener("error", () => l.replaceWith(h("h1", {}, g.name))); return l; })()
    : h("h1", {}, g.name);
  const year = d.release_date && (d.release_date.match(/\b(19|20)\d{2}\b/) || [])[0];
  const pill = (iconName, text, cls = "") => h("span", { class: `pill ${cls}`.trim() }, iconName ? icon(iconName) : null, text);
  const meta = h("div", { class: "meta" },
    g.running ? pill(null, "Running", "running") : null,
    pill(g.provider === "steam" ? "steam" : "gamepad", p.name),
    !g.installed && !dl ? pill(null, "Not installed") : null,
    year ? pill(null, year) : null,
    (d.developers || [])[0] ? pill(null, d.developers[0]) : null,
    g.playtime_minutes ? pill("clock", duration(g.playtime_minutes * 60)) : null,
    g.size_on_disk ? pill("disk", bytes(g.size_on_disk)) : null);
  hero.append(h("div", { class: "over" },
    h("div", { class: "title-block" }, title, meta),
    h("div", { class: "bottom" }, actions)));

  const download = dl || (g.progress && g.state !== "installed" ? { progress: g.progress, state: g.state } : null);
  const downloadPanel = download ? h("div", { class: "panel stack download-panel" },
    h("div", { class: "row spread" }, h("h3", {}, icon(download.state === "paused" ? "pause" : "download"), stateLabels[download.state] || download.state),
      h("span", { class: "muted small" }, `${bytes(download.progress.bytes_downloaded)} / ${bytes(download.progress.bytes_total)}`,
        download.progress.speed_bps ? ` · ${bytes(download.progress.speed_bps)}/s` : "",
        download.progress.eta_seconds ? ` · ${duration(download.progress.eta_seconds)} left` : "")),
    (() => { const b = bar(download.progress.percent); b.setAttribute("data-progress", `${g.provider}/${g.id}`); return b; })(),
    download.hint ? h("div", { class: "small muted" }, download.hint) : null) : null;

  const chips = (items) => items && items.length ? h("div", { class: "chips" }, items.map((t) => h("span", { class: "chip static" }, t))) : null;
  const libLink = (key, value) => h("a", { class: "chip", href: `#/library?${new URLSearchParams([[key, value]])}` }, value);

  let description;
  if (d.description) {
    description = h("div", { class: "description" }, d.description);
    if (d.description.length > 900) {
      description.classList.add("clamped");
      const more = h("button", { class: "btn small ghost", onclick: () => { description.classList.remove("clamped"); more.remove(); } }, "Read more");
      description = h("div", { class: "stack tight" }, description, more);
    }
  } else {
    description = h("p", { class: "muted" }, caps.metadata ? "No description available." : `${p.name} provides no description.`);
  }

  const main = h("div", { class: "stack" },
    downloadPanel,
    d.short_description && d.short_description !== d.description ? h("p", { class: "lead-text" }, d.short_description) : null,
    description,
    d.screenshots && d.screenshots.length ? h("div", {}, h("h2", {}, "Screenshots", h("span", { class: "n" }, Math.min(12, d.screenshots.length))),
      h("div", { class: "shots" }, d.screenshots.slice(0, 12).map((s) =>
        h("a", { href: s.full, target: "_blank", rel: "noopener noreferrer" }, h("img", { src: s.thumbnail || s.full, alt: "", loading: "lazy", referrerpolicy: "no-referrer" }))))) : null,
    d.movies && d.movies.find((m) => m.mp4) ? h("div", {}, h("h2", {}, "Trailer"), (() => {
      const m = d.movies.find((x) => x.mp4);
      return h("video", { class: "trailer", controls: true, preload: "none", poster: m.thumbnail || null, src: m.mp4 });
    })()) : d.movies && d.movies.find((m) => m.youtube) ? h("div", {}, h("h2", {}, "Videos"),
      h("div", { class: "shots" }, d.movies.filter((m) => m.youtube).slice(0, 6).map((m) =>
        h("a", { class: "video", href: `https://www.youtube.com/watch?v=${encodeURIComponent(m.youtube)}`, target: "_blank", rel: "noopener noreferrer", title: m.name || "Video" },
          h("img", { src: m.thumbnail, alt: "", loading: "lazy", referrerpolicy: "no-referrer" }), h("span", { class: "play" }, h("span", {}, icon("play", "fill"))))))) : null);

  const facts = [
    ["State", g.running ? "Running" : stateLabels[g.state] || g.state],
    ["Developers", (d.developers || []).join(", ")],
    ["Publishers", (d.publishers || []).join(", ")],
    ["Release", d.release_date],
    ["Platforms", (d.platforms || []).join(", ")],
    ["Controller", d.controller_support],
    ["Metacritic", d.metacritic ? String(d.metacritic.score) : ""],
    ["Rating", d.rating ? `${d.rating} / 100` : ""],
    ["Size", g.size_on_disk ? bytes(g.size_on_disk) : ""],
    ["Playtime", g.playtime_minutes ? duration(g.playtime_minutes * 60) : ""],
    ["Last played", g.last_played ? new Date(g.last_played).toLocaleString() : ""],
    ["Provider", p.name],
    ["Folder", g.install_dir],
    ["Id", `${g.provider}/${g.id}`],
  ].filter(([, v]) => v);

  const side = h("div", { class: "stack side" },
    g.artwork && g.artwork.portrait ? (() => {
      const c = h("img", { class: "side-cover", src: g.artwork.portrait, alt: "", referrerpolicy: "no-referrer" });
      c.addEventListener("error", () => c.remove()); return c; })() : null,
    h("div", { class: "panel" }, h("dl", { class: "kv small lines" }, facts.map(([k, v]) => [h("dt", {}, k), h("dd", { class: k === "Folder" || k === "Id" ? "mono" : null }, v)]))),
    g.categories && g.categories.length ? h("div", {}, h("div", { class: "chips-label" }, "Categories"), h("div", { class: "chips" }, g.categories.map((c) => libLink("category", c)))) : null,
    g.tags && g.tags.length ? h("div", {}, h("div", { class: "chips-label" }, "Tags"), h("div", { class: "chips" }, g.tags.map((t) => libLink("tag", t)))) : null,
    d.website || d.url ? h("div", { class: "row" },
      d.website ? h("a", { class: "btn small", href: d.website, target: "_blank", rel: "noopener noreferrer" }, icon("globe"), "Website") : null,
      d.url ? h("a", { class: "btn small", href: d.url, target: "_blank", rel: "noopener noreferrer" }, icon("external"), sourceName(d.url)) : null) : null,
    d.source && d.source !== "custom" ? h("div", { class: "small muted" }, "Details from ", d.source.split("+").filter((x) => x !== "custom").map((x) => sourceLabels[x] || x).join(" and ")) : null,
    !g.tags && d.features ? chips(d.features) : null);

  return h("div", { class: "page" },
    ambient,
    h("a", { class: "back", href: "#/library" }, icon("back"), "Library"),
    hero,
    h("div", { class: "game-layout" }, main, side));
}

const sourceLabels = { "steam-store": "the Steam store", igdb: "IGDB" };
function sourceName(url) {
  if (url.includes("igdb.com")) return "IGDB";
  if (url.includes("steampowered.com")) return "Steam store";
  return "Source";
}

// ---------------------------------------------------------------------------
// Media: the SteamGridDB and IGDB games a game takes its artwork and details
// from, and the images chosen among what the sources offer.

const mediaKinds = [
  ["portrait", "Cover", "Library capsule, 600×900"],
  ["portrait_clean", "Cover without logo", "600×900 cover with no title on it, for screens that draw the name themselves"],
  ["hero", "Background", "Wide image behind the game page"],
  ["logo", "Logo", "Transparent title shown over the background"],
  ["header", "Banner", "Wide capsule, 460×215"],
  ["icon", "Icon", "Square icon"],
];
// The order of the source groups and filter chips in the picker.
const mediaSourceOrder = ["steamgriddb", "igdb", "provider"];
// The picker's source filter, remembered for the browser session.
const mediaFilterKey = "sunlight.media.source";
function loadMediaFilter() {
  try { return sessionStorage.getItem(mediaFilterKey) || "all"; } catch { return "all"; }
}
function saveMediaFilter(v) {
  try { sessionStorage.setItem(mediaFilterKey, v); } catch { /* private mode: page only */ }
}
const mediaSources = {
  steamgriddb: { label: "SteamGridDB", key: "steamgriddb_id", site: (id) => `https://www.steamgriddb.com/game/${id}`,
    help: "Community artwork: covers, backgrounds, logos, banners and icons." },
  igdb: { label: "IGDB", key: "igdb_id", site: null,
    help: "Details (description, release, genres), the cover, artworks and screenshots." },
};

async function viewMedia(r) {
  const [pid, id] = r.parts;
  const enc = encodeURIComponent;
  const base = `/v1/manage/games/${enc(pid)}/${enc(id)}/media`;
  const gameHash = `#/game/${enc(pid)}/${enc(id)}`;
  const p = providerOf(pid);
  let data = await api("GET", base);

  // What the user is choosing, saved by "Save".
  const fromOverride = (o) => ({ steamgriddb_id: o.steamgriddb_id || 0, igdb_id: o.igdb_id || 0, artwork: { ...(o.artwork || {}) } });
  let pick = fromOverride(data.override || {});
  let saved = JSON.stringify(pick);
  let kind = mediaKinds.some(([k]) => k === r.query.get("kind")) ? r.query.get("kind") : "portrait";
  let loading = false;
  let mediaFilter = loadMediaFilter(); // "all" or a candidate source
  const search = {
    steamgriddb: { q: data.game.name, results: null, busy: false, open: false },
    igdb: { q: data.game.name, results: null, busy: false, open: false },
  };

  const root = h("div", { class: "page media-page" });
  const dirty = () => JSON.stringify(pick) !== saved;

  // display gives a URL the browser can show for an artwork value (local
  // files from the provider have a thumb served by Sunlight).
  const display = (k, v) => {
    if (!v) return "";
    const c = data.candidates.find((x) => x.kind === k && x.url === v) || data.candidates.find((x) => x.url === v);
    if (c && c.thumb && c.source === "provider") return c.thumb;
    return v.startsWith("/") && !v.startsWith("/v1/") ? "" : v;
  };
  const effective = (k) => pick.artwork[k] ? display(k, pick.artwork[k]) : data.automatic[k] || "";

  const reload = async (preview) => {
    loading = true; draw();
    try {
      const q = new URLSearchParams();
      if (preview) { q.set("steamgriddb_id", pick.steamgriddb_id); q.set("igdb_id", pick.igdb_id); }
      data = await api("GET", base + (preview ? `?${q}` : ""));
    } catch (e) {
      toast(e.message, "error");
    } finally {
      loading = false; draw();
    }
  };

  const img = (src, cls, alt = "") => {
    if (!src) return null;
    const el = h("img", { src, alt, class: cls || null, loading: "lazy", referrerpolicy: "no-referrer" });
    el.addEventListener("error", () => el.remove());
    return el;
  };

  function previewPanel() {
    const bg = effective("hero") || effective("header");
    const logo = effective("logo");
    return h("div", { class: "media-preview" },
      bg ? img(bg, "bg") : h("div", { class: "bg-empty" }, icon("image")),
      h("div", { class: "over" },
        logo ? img(logo, "logo", data.game.name) : h("h1", {}, data.game.name),
        h("div", { class: "row" }, effective("icon") ? img(effective("icon"), "app-icon") : null,
          h("span", { class: "pill" }, p.name))),
      (() => { const c = (kind === "portrait_clean" && effective("portrait_clean")) || effective("portrait"); return c ? img(c, "cover") : null; })());
  }

  function sourceCard(name) {
    const src = mediaSources[name];
    const st = data[name] || {};
    const s = search[name];
    const chosen = pick[src.key];
    const auto = data.defaults[src.key];
    const head = h("div", { class: "panel-head" },
      h("h3", {}, icon(name === "igdb" ? "info" : "image"), src.label),
      st.enabled ? h("span", { class: `chip static ${chosen ? "accent" : ""}` }, chosen ? "Chosen by you" : auto ? "Set by the provider" : "Automatic") : null);
    if (!st.enabled) {
      return h("div", { class: "panel stack source-card" }, head,
        h("p", { class: "muted small" }, src.help),
        h("p", { class: "small" }, name === "igdb" ? "Add your Twitch client id and secret in " : "Add your SteamGridDB API key in ",
          h("a", { href: "#/settings" }, "Settings › Artwork and metadata"), " to use it."));
    }
    const g = st.game;
    let match;
    if (loading) {
      match = h("div", { class: "match muted small" }, "Asking ", src.label, "…");
    } else if (g) {
      const meta = [g.year, (g.platforms || []).slice(0, 4).join(", ")].filter(Boolean).join(" · ");
      match = h("div", { class: "match" },
        g.cover ? img(g.cover, "thumb") : null,
        h("div", { class: "grow" },
          h("div", { class: "name" }, g.name, g.verified ? h("span", { class: "chip static ok tiny" }, "verified") : null),
          h("div", { class: "muted small" }, meta ? `${meta} · ` : "", "id ", h("span", { class: "mono" }, String(g.id)))),
        g.url || src.site ? h("a", { class: "btn small ghost icon-only", href: g.url || src.site(g.id), target: "_blank", rel: "noopener noreferrer", title: `Open on ${src.label}`, "aria-label": `Open on ${src.label}` }, icon("external")) : null);
    } else {
      match = h("div", { class: "match" }, h("div", { class: "grow small warn" }, icon("alert"), " ", st.error ? `Nothing found (${st.error}).` : "Nothing found."),);
    }

    const results = s.results ? (s.results.length ? h("div", { class: "results" }, s.results.map((x) => {
      const meta = [x.year, (x.platforms || []).slice(0, 4).join(", ")].filter(Boolean).join(" · ");
      const current = g && g.id === x.id;
      return h("div", { class: `result ${current ? "on" : ""}`.trim() },
        name === "igdb" ? (x.cover ? img(x.cover, "thumb") : h("span", { class: "thumb" })) : null,
        h("div", { class: "grow" }, h("div", { class: "name" }, x.name, x.verified ? h("span", { class: "chip static ok tiny" }, "verified") : null),
          h("div", { class: "muted small" }, meta ? `${meta} · ` : "", "id ", String(x.id))),
        current ? h("span", { class: "chip static accent" }, icon("check"), "In use")
          : h("button", { type: "button", class: "btn small", onclick: () => { pick[src.key] = x.id; s.open = false; reload(true); } }, "Use"));
    })) : h("p", { class: "muted small" }, "No game found.")) : null;

    const input = h("input", { type: "search", value: s.q, placeholder: "Game name, or its id", "aria-label": `Search ${src.label}`,
      oninput: (e) => { s.q = e.target.value; } });
    const doSearch = async (e) => {
      e.preventDefault();
      const q = s.q.trim();
      if (!q) return;
      if (/^\d+$/.test(q)) { pick[src.key] = Number(q); s.open = false; reload(true); return; }
      s.busy = true; draw();
      try {
        const res = await api("GET", `/v1/manage/media/search?source=${name}&q=${enc(q)}`);
        s.results = res.results || [];
      } catch (err) {
        toast(err.message, "error");
      } finally {
        s.busy = false; draw();
        const again = root.querySelector(`[data-search=${name}] input`);
        if (again) again.focus();
      }
    };
    const form = s.open ? h("div", { class: "stack tight" },
      h("form", { class: "row nowrap", "data-search": name, onsubmit: doSearch }, input,
        h("button", { class: "btn", type: "submit", disabled: s.busy }, icon("search"), s.busy ? "Searching…" : "Search")),
      results) : null;

    return h("div", { class: "panel stack source-card" }, head,
      h("p", { class: "muted small" }, src.help),
      match,
      h("div", { class: "row" },
        h("button", { type: "button", class: `btn small ${s.open ? "ghost" : ""}`.trim(), onclick: () => { s.open = !s.open; draw(); if (s.open) { const i = root.querySelector(`[data-search=${name}] input`); if (i) { i.focus(); i.select(); } } } },
          icon(s.open ? "x" : "search"), s.open ? "Close" : "Not the right game?"),
        chosen ? h("button", { type: "button", class: "btn small ghost", onclick: () => { pick[src.key] = 0; reload(true); } }, icon("refresh"), "Back to automatic") : null),
      form);
  }

  function artworkPanel() {
    const counts = {};
    for (const c of data.candidates) counts[c.kind] = (counts[c.kind] || 0) + 1;
    const tabs = h("div", { class: "seg tabs media-tabs", role: "tablist" }, mediaKinds.map(([k, label]) =>
      h("button", { type: "button", role: "tab", class: k === kind ? "on" : null, "aria-selected": String(k === kind),
        onclick: () => { kind = k; draw(); } }, label, counts[k] ? h("span", { class: "n" }, String(counts[k])) : null,
        pick.artwork[k] ? h("span", { class: "dot", title: "Chosen by you" }) : null)));
    const [, label, help] = mediaKinds.find(([k]) => k === kind);
    const chosen = pick.artwork[kind] || "";
    const select = (v) => { if (v) pick.artwork[kind] = v; else delete pick.artwork[kind]; draw(); };
    const tile = (src, on, caption, onclick, extra) => {
      const t = h("button", { type: "button", class: `pick k-${kind} ${on ? "on" : ""}`.trim(), "aria-pressed": String(on), onclick },
        h("div", { class: "img" }, src ? img(src) : h("span", { class: "muted small" }, "None")),
        on ? h("span", { class: "tick" }, icon("check")) : null,
        extra || null,
        h("div", { class: "cap" }, caption));
      const im = t.querySelector("img");
      if (im && !extra) im.addEventListener("error", () => t.remove()); // dead image: drop the tile
      return t;
    };
    const srcLabel = (name) => name === "provider" ? p.name : (mediaSources[name] || {}).label || name;
    const candTile = (c) => tile(c.thumb || c.url, chosen === c.url,
      [h("span", {}, c.width && c.height ? `${c.width}×${c.height}` : c.style || "image"), c.width && c.height && c.style ? h("span", {}, c.style) : null],
      () => select(chosen === c.url ? "" : c.url));

    // Candidates of this kind. A cover without logo can also be any regular
    // cover (it may show the logo, so those are listed below, apart).
    const list = data.candidates.filter((c) => c.kind === kind);
    const others = kind === "portrait_clean"
      ? data.candidates.filter((c) => c.kind === "portrait" && !list.some((x) => x.url === c.url)) : [];

    // Source filter: only the sources that offered something for this game.
    const offered = mediaSourceOrder.filter((n) => data.candidates.some((c) => c.source === n));
    for (const c of data.candidates) if (!offered.includes(c.source)) offered.push(c.source);
    const filter = offered.includes(mediaFilter) ? mediaFilter : "all";
    const shown = (c) => filter === "all" || c.source === filter;
    const filterBar = offered.length > 1 ? h("div", { class: "chips media-filter", role: "group", "aria-label": "Show images from" },
      ["all", ...offered].map((n) => {
        const all = list.concat(others);
        const n0 = n === "all" ? all.length : all.filter((c) => c.source === n).length;
        return h("button", { type: "button", class: `chip ${n === filter ? "on" : ""}`.trim(), "aria-pressed": String(n === filter),
          onclick: () => { mediaFilter = n; saveMediaFilter(n); draw(); } },
          n === "all" ? "All" : srcLabel(n), h("span", { class: "n" }, String(n0)));
      })) : null;

    // groups lays candidates out under one heading per source.
    const groups = (cands) => offered.filter((n) => filter === "all" || n === filter).map((n) => {
      const of = cands.filter((c) => c.source === n);
      if (!of.length) return null;
      return h("section", { class: "pick-group" },
        h("h4", { class: `pick-group-head s-${n}` }, srcLabel(n), h("span", { class: "n" }, String(of.length))),
        h("div", { class: `pick-grid g-${kind}` }, of.map(candTile)));
    }).filter(Boolean);

    const top = [tile(data.automatic[kind], !chosen, [h("span", { class: "src" }, "Automatic"), h("span", {}, data.automatic[kind] ? "best match" : "none found")],
      () => select(""), h("span", { class: "auto-badge" }, icon("sparkles"), "Auto"))];
    if (chosen && !list.some((c) => c.url === chosen) && !others.some((c) => c.url === chosen)) {
      top.push(tile(display(kind, chosen), true, [h("span", { class: "src" }, "Your choice"), h("span", {}, "saved")], () => {}));
    }

    const urlInput = h("input", { type: "url", placeholder: "https://…/image.png", "aria-label": "Image URL" });
    const sourcesOff = !data.steamgriddb.enabled && !data.igdb.enabled;
    const visible = list.filter(shown).length;
    let empty = null;
    if (!loading && visible === 0) {
      if (kind === "portrait_clean") {
        empty = !data.steamgriddb.enabled ? "Only SteamGridDB offers covers without a logo: add its key in Settings."
          : filter !== "all" && filter !== "steamgriddb" ? `Only SteamGridDB offers covers without a logo.`
            : "SteamGridDB has no cover without logo for this game: clients use the background instead. You can still pick one of the covers below, or paste a URL.";
      } else if (list.length === 0) {
        empty = sourcesOff ? "Add a SteamGridDB key or IGDB credentials in Settings to get more images." : `No ${label.toLowerCase()} offered by the sources for this game.`;
      } else {
        empty = `No ${label.toLowerCase()} from ${srcLabel(filter)} for this game.`;
      }
    }
    const autoHelp = kind === "portrait_clean"
      ? ["Pick an image, or keep the automatic one (", data.steamgriddb.enabled ? "SteamGridDB only" : "none without a SteamGridDB key", ": other sources put the logo on their covers)."]
      : ["Pick an image, or keep the automatic one (", data.steamgriddb.enabled ? "SteamGridDB first, then " : "", p.name, data.igdb.enabled ? ", then IGDB" : "", ")."];
    const otherShown = others.filter(shown);
    return h("div", { class: "panel stack" },
      h("div", { class: "panel-head" }, h("h3", {}, icon("image"), "Artwork"), tabs),
      h("p", { class: "muted small" }, help, ". ", ...autoHelp),
      filterBar,
      loading ? h("div", { class: "pick-grid" }, Array.from({ length: 6 }, () => h("div", { class: `pick k-${kind} skeleton` }, h("div", { class: "img" })))) :
        h("div", { class: "stack" }, h("div", { class: `pick-grid g-${kind}` }, top), ...groups(list)),
      empty ? h("p", { class: "muted small" }, empty) : null,
      !loading && otherShown.length ? h("div", { class: "pick-others stack" },
        h("div", { class: "pick-others-head" }, h("strong", {}, "Regular covers"), h("span", { class: "n" }, String(otherShown.length)),
          h("span", { class: "muted small" }, "They may show the logo; pick one to use it as the cover without logo anyway.")),
        ...groups(others)) : null,
      h("form", { class: "row nowrap url-row", onsubmit: (e) => {
        e.preventDefault();
        const v = urlInput.value.trim();
        if (!/^https:\/\//.test(v)) { toast("Use an https:// image URL", "error"); return; }
        select(v);
      } }, urlInput, h("button", { class: "btn", type: "submit" }, icon("link"), "Use this URL")));
  }

  function draw() {
    const y = window.scrollY;
    const save = h("button", { class: "btn primary", disabled: !dirty() || loading, onclick: async (e) => {
      const res = await act(e.currentTarget, () => api("PUT", base, pick), "Artwork saved");
      if (!res) return;
      pick = fromOverride(res.override || {});
      saved = JSON.stringify(pick);
      reload(false);
    } }, icon("check"), "Save");
    const resetAll = h("button", { class: "btn ghost", title: "Forget every choice below (save to apply)", disabled: loading || JSON.stringify(pick) === JSON.stringify(fromOverride({})),
      onclick: () => { pick = fromOverride({}); reload(true); } }, "Everything automatic");
    clear(root).append(
      data.automatic.hero ? h("div", { class: "ambient", "aria-hidden": "true" }, img(data.automatic.hero)) : "", // DOM append writes null as text
      h("a", { class: "back", href: gameHash }, icon("back"), data.game.name),
      h("div", { class: "page-head" },
        h("div", {}, h("h1", {}, "Artwork and sources"),
          h("div", { class: "sub" }, "Choose where ", data.game.name, " takes its images and details from. Every client of this PC sees the same choice.")),
        h("div", { class: "actions" },
          h("button", { class: "btn", disabled: loading, title: "Ask SteamGridDB and IGDB again, ignoring what Sunlight remembers",
            onclick: async (e) => {
              const res = await act(e.currentTarget, () => api("POST", `${base}/refresh`), "Artwork and details refreshed");
              if (res) reload(dirty());
            } }, icon("refresh"), "Refresh from sources"), resetAll)),
      previewPanel(),
      h("div", { class: "grid-2 section" }, sourceCard("steamgriddb"), sourceCard("igdb")),
      h("div", { class: "section" }, artworkPanel()),
      h("div", { class: "form-actions" }, save, h("a", { class: "btn", href: gameHash }, dirty() ? "Cancel" : "Back to the game"),
        h("span", { class: "grow" }), dirty() ? h("span", { class: "muted small unsaved" }, "Unsaved changes") : null));
    if (root.isConnected) window.scrollTo(0, y);
  }

  draw();
  return root;
}

// ---------------------------------------------------------------------------
// Ready detection: how `sunlight launch` decides that a launched game is on
// screen (event game.ready). Probes: the game's window in full screen (the
// default), a window title, a reference image, a log line, a command.

const probeKinds = [
  ["fullscreen", "Full screen", "A window of the game (or titled like the pattern) covers the screen."],
  ["window", "Window", "A window of the game (or titled like the pattern) is shown, in full screen or not."],
  ["image", "Image", "A part of the screen looks like a reference image (a menu, a logo)."],
  ["log", "Log line", "A line matching a pattern is written to a file after the launch."],
  ["command", "Command", "A command, run again and again, exits with 0."],
];

// uploadImage posts a screenshot file as the raw body.
async function uploadImage(file) {
  const resp = await fetch("/v1/manage/ready/upload", {
    method: "POST", credentials: "same-origin", body: file,
    headers: { Accept: "application/json", "Content-Type": file.type || "application/octet-stream", "X-Sunlight-CSRF": state.session ? state.session.csrf : "" },
  });
  let data = null;
  try { data = await resp.json(); } catch { /* empty body */ }
  if (!resp.ok) throw new APIError(resp.status, data && data.error ? data.error.code : "http", data && data.error ? data.error.message : `HTTP ${resp.status}`);
  return data;
}

async function viewReady(r) {
  const [pid, id] = r.parts;
  const enc = encodeURIComponent;
  const base = `/v1/manage/games/${enc(pid)}/${enc(id)}/ready`;
  const gameHash = `#/game/${enc(pid)}/${enc(id)}`;
  const [info0, game] = await Promise.all([api("GET", base), api("GET", `/v1/games/${enc(pid)}/${enc(id)}`).catch(() => ({ name: id }))]);
  let info = info0;
  const copy = (v) => JSON.parse(JSON.stringify(v || {}));
  // cfg is what "Save" stores: the override, or a copy of the default to edit.
  let cfg = copy(info.override || info.default);
  let saved = JSON.stringify(cfg);
  let results = null; // the last test, by probe index
  let testing = false;
  let crop = null; // {index, grab, region, busy}
  const root = h("div", { class: "page ready-page" });
  const dirty = () => JSON.stringify(cfg) !== saved;
  const unsaved = h("span", { class: "muted small unsaved" });
  const touch = () => { unsaved.textContent = dirty() ? "Unsaved changes" : ""; saveBtn.disabled = !dirty(); };
  const saveBtn = h("button", { class: "btn primary", onclick: async (e) => {
    const res = await act(e.currentTarget, () => api("PUT", base, cfg), "Ready detection saved");
    if (res) { info = res; cfg = copy(res.override || res.default); saved = JSON.stringify(cfg); draw(); }
  } }, icon("check"), "Save");

  const num = (obj, key, attrs) => h("input", { type: "number", value: obj[key] ?? "", ...attrs,
    oninput: (e) => { const v = e.target.value.trim(); if (v === "") delete obj[key]; else obj[key] = Number(v); touch(); } });
  const text = (obj, key, attrs) => h("input", { type: "text", value: obj[key] || "", spellcheck: "false", ...attrs,
    oninput: (e) => { const v = e.target.value.trim(); if (v === "") delete obj[key]; else obj[key] = v; touch(); } });
  const field = (label, input, help, wide) => h("label", { class: `field${wide ? " wide" : ""}` }, h("span", {}, label), input, help ? h("small", { class: "muted" }, help) : null);

  function resultChip(i) {
    const res = results && results[i];
    if (!res) return null;
    const score = res.score !== undefined ? ` · score ${res.score.toFixed(3)}${res.threshold ? ` / ${res.threshold}` : ""}` : "";
    if (res.error) return h("div", { class: "small error" }, icon("alert"), " ", res.error, score);
    if (res.note && !res.matched && res.score === undefined && res.type !== "log") return h("div", { class: "small muted" }, icon("info"), " ", res.note);
    return h("div", { class: `small ${res.matched ? "ok-text" : "warn"}` }, icon(res.matched ? "check" : "x"), " ",
      res.matched ? "Matches now" : "Does not match now", score, res.note ? h("span", { class: "muted" }, ` (${res.note})`) : null);
  }

  function cropEditor(p) {
    const g = crop.grab;
    const sel = h("div", { class: "crop-sel" });
    const place = () => {
      const rg = crop.region;
      sel.style.display = rg && rg.w > 0 ? "block" : "none";
      if (rg) Object.assign(sel.style, { left: `${rg.x * 100}%`, top: `${rg.y * 100}%`, width: `${rg.w * 100}%`, height: `${rg.h * 100}%` });
      saveRef.disabled = !(crop.region && crop.region.w > 0.005 && crop.region.h > 0.005) || crop.busy;
      size.textContent = crop.region && crop.region.w ? `${Math.round(crop.region.w * g.width)}×${Math.round(crop.region.h * g.height)} px` : "Drag over the image to select the part to look for.";
    };
    const clamp = (v) => Math.min(1, Math.max(0, v));
    const pic = h("img", { src: g.image, alt: "Screen", draggable: "false" });
    const box = h("div", { class: "crop-box" }, pic, sel);
    let start = null;
    const at = (e) => { const b = pic.getBoundingClientRect(); return [clamp((e.clientX - b.left) / b.width), clamp((e.clientY - b.top) / b.height)]; };
    box.addEventListener("pointerdown", (e) => { e.preventDefault(); box.setPointerCapture(e.pointerId); start = at(e); crop.region = { x: start[0], y: start[1], w: 0, h: 0 }; place(); });
    box.addEventListener("pointermove", (e) => {
      if (!start) return;
      const [x, y] = at(e);
      crop.region = { x: Math.min(x, start[0]), y: Math.min(y, start[1]), w: Math.abs(x - start[0]), h: Math.abs(y - start[1]) };
      place();
    });
    box.addEventListener("pointerup", () => { start = null; });
    const size = h("span", { class: "muted small" });
    const saveRef = h("button", { class: "btn primary small", type: "button", onclick: async (e) => {
      const rg = crop.region;
      const round = (v) => Math.round(v * 10000) / 10000;
      const region = { x: round(rg.x), y: round(rg.y), w: round(rg.w), h: round(rg.h) };
      const res = await act(e.currentTarget, () => api("POST", `${base}/reference`, { grab_id: g.grab_id, region }), "Reference saved: save the page to use it");
      if (!res) return;
      p.image = res.image; p.region = res.region; crop = null; touch(); draw();
    } }, icon("check"), "Use this part as the reference");
    place();
    return h("div", { class: "stack tight crop" },
      h("p", { class: "muted small" }, `Screen ${g.width}×${g.height}. Select a part that only shows once the game is ready (a menu title, a logo): the same part of the screen is compared during a launch, at any resolution.`),
      box,
      h("div", { class: "row" }, saveRef, h("button", { class: "btn small ghost", type: "button", onclick: () => { crop = null; draw(); } }, "Cancel"), size));
  }

  async function grabFor(i, how, input) {
    try {
      crop = { index: i, busy: true, grab: null, region: null }; draw();
      const g = how === "upload" ? await uploadImage(input) : await api("POST", "/v1/manage/ready/grab");
      const p = cfg.probes[i];
      crop = { index: i, grab: g, region: p.region ? { ...p.region } : null, busy: false };
    } catch (e) {
      toast(e.message, "error");
      crop = null;
    }
    draw();
  }

  function probeFields(p, i) {
    const t = p.type;
    if (t === "fullscreen" || t === "window") {
      return [
        field("Whose windows", h("select", { onchange: (e) => { if (e.target.value === "any") p.owner = "any"; else delete p.owner; touch(); draw(); } },
          h("option", { value: "game", selected: p.owner !== "any" }, "The game's processes"),
          h("option", { value: "any", selected: p.owner === "any" }, "Any process (a title is required)")),
        "Any process: for games started by a launcher or a client that is already running, like Steam Big Picture."),
        field("Title (regular expression)", text(p, "title", { class: "mono", placeholder: p.owner === "any" ? "^Steam Big Picture Mode$" : "optional, e.g. ^Ocarina" }),
          "Only windows whose title matches. (?i) at the start ignores case."),
      ];
    }
    if (t === "image") {
      const ref = p.image ? (p.image.startsWith("/") ? h("div", { class: "mono small" }, p.image)
        : h("img", { class: "ready-ref", src: `/v1/manage/ready/images/${enc(p.image)}`, alt: "Reference image" })) : h("div", { class: "muted small" }, "No reference image yet.");
      const file = h("input", { type: "file", accept: "image/png,image/jpeg", class: "hidden", onchange: (e) => { if (e.target.files[0]) grabFor(i, "upload", e.target.files[0]); } });
      const rg = p.region;
      return [
        h("div", { class: "wide stack tight" },
          h("div", { class: "row" }, ref, rg ? h("span", { class: "muted small" }, `Region x ${(rg.x * 100).toFixed(1)}% y ${(rg.y * 100).toFixed(1)}% · ${(rg.w * 100).toFixed(1)}% × ${(rg.h * 100).toFixed(1)}% of the screen`) : p.image ? h("span", { class: "muted small" }, "Whole screen") : null),
          crop && crop.index === i ? (crop.busy ? h("div", { class: "muted small" }, "Capturing…") : cropEditor(p)) :
            h("div", { class: "row" },
              h("button", { class: "btn small", type: "button", title: "Capture what the PC shows now: start the game and wait for the screen to look for", onclick: () => grabFor(i, "grab") }, icon("image"), "Grab the PC's screen"),
              h("button", { class: "btn small", type: "button", onclick: () => file.click() }, icon("download"), "Upload a screenshot"), file)),
        field("Threshold", num(p, "threshold", { min: "0.5", max: "1", step: "0.01", placeholder: "0.9" }), "Similarity from 0 to 1 needed (0.9 by default). Test shows the current score."),
      ];
    }
    if (t === "log") {
      return [
        field("File", text(p, "path", { class: "mono", placeholder: "~/.local/share/emulator/log.txt" }), "Absolute path, ~/ for the home folder. Only what is written after the launch counts."),
        field("Pattern (regular expression)", text(p, "pattern", { class: "mono", placeholder: "Boot finished" })),
      ];
    }
    if (t === "command") {
      return [
        field("Command", text(p, "command", { class: "mono", placeholder: "curl -sf http://localhost:8080/ready" }), "Ready when it exits with 0. It gets SUNLIGHT_PROVIDER, SUNLIGHT_GAME_ID and SUNLIGHT_PIDS.", true),
        h("label", { class: "check field-bool" }, h("input", { type: "checkbox", checked: Boolean(p.shell), onchange: (e) => { if (e.target.checked) p.shell = true; else delete p.shell; touch(); } }),
          h("span", {}, "Run with the shell", h("small", { class: "muted" }, " (sh -c, cmd /C on Windows)"))),
        field("Every (ms)", num(p, "interval_ms", { min: "100", step: "100", placeholder: "1000" })),
      ];
    }
    return [];
  }

  function probeCard(p, i) {
    const [, label, help] = probeKinds.find(([k]) => k === p.type) || [p.type, p.type, ""];
    return h("div", { class: "panel stack probe" },
      h("div", { class: "panel-head" },
        h("h3", {}, icon({ image: "image", log: "terminal", command: "terminal" }[p.type] || "gamepad"), label),
        h("div", { class: "row" },
          h("select", { "aria-label": "Probe type", onchange: (e) => { cfg.probes[i] = { type: e.target.value }; crop = null; touch(); draw(); } },
            probeKinds.map(([k, l]) => h("option", { value: k, selected: k === p.type }, l))),
          h("button", { class: "btn small danger icon-only", type: "button", title: "Remove", "aria-label": "Remove", onclick: () => { cfg.probes.splice(i, 1); if (!cfg.probes.length) delete cfg.probes; crop = null; touch(); draw(); } }, icon("trash")))),
      h("p", { class: "muted small" }, help),
      h("div", { class: "form-grid" }, probeFields(p, i),
        field("Wait after a match (ms)", num(p, "delay_ms", { min: "0", max: "60000", step: "500", placeholder: "0" }), "Counts the probe as matched this long after it matched, e.g. for a log line written before the game's fade-in.")),
      resultChip(i));
  }

  function draw() {
    const y = window.scrollY;
    const probes = cfg.probes || [];
    const def = !info.override;
    const timeoutHint = String(info.timeout_seconds && !cfg.timeout_seconds ? info.timeout_seconds : 120);
    const general = h("section", { class: "panel stack" },
      h("h3", {}, icon("settings"), "When is the game ready?"),
      h("label", { class: "check field-bool" }, h("input", { type: "checkbox", checked: Boolean(cfg.immediate), onchange: (e) => { if (e.target.checked) { cfg.immediate = true; delete cfg.probes; } else delete cfg.immediate; touch(); draw(); } }),
        h("span", {}, "Ready at once", h("small", { class: "muted" }, " Nothing to wait for (a desktop, a tool): no probe."))),
      cfg.immediate ? null : h("div", { class: "form-grid" },
        field("Combine the probes", h("select", { onchange: (e) => { if (e.target.value === "all") cfg.match = "all"; else delete cfg.match; touch(); } },
          h("option", { value: "any", selected: cfg.match !== "all" }, "Any probe is enough"),
          h("option", { value: "all", selected: cfg.match === "all" }, "Every probe at the same time"))),
        field("Give up after (seconds)", num(cfg, "timeout_seconds", { min: "1", max: "3600", placeholder: timeoutHint }),
          "Then the event says timeout: clients do not show the stream by themselves, they offer to show it anyway."),
        field("Steady for (ms)", num(cfg, "debounce_ms", { min: "0", max: "60000", step: "50", placeholder: "750" }),
          "Window and image probes must hold this long, so a splash screen does not count.")));
    const list = cfg.immediate ? [] : probes.map(probeCard);
    const addRow = cfg.immediate ? null : h("div", { class: "row" }, h("span", { class: "muted small" }, probes.length ? "Add a probe:" : "No probe: the game's window in full screen (the default). Add a probe:"),
      probeKinds.map(([k, l]) => h("button", { class: "btn small", type: "button", disabled: probes.length >= 8, onclick: () => {
        cfg.probes = [...probes, { type: k }]; touch(); draw();
      } }, icon("plus"), l)));
    const testBtn = h("button", { class: "btn", disabled: testing, title: "Check these probes now against the PC's screen, files and commands", onclick: async () => {
      testing = true; draw();
      try {
        const res = await api("POST", `${base}/test`, cfg);
        results = res.probes;
        if (!probes.length && !cfg.immediate) toast(res.probes[0] && res.probes[0].note ? res.probes[0].note : "Default probe tested", "");
        if (!res.display) toast(`No display from the server: ${res.display_error || "unknown"}`, "error");
      } catch (e) { toast(e.message, "error"); }
      testing = false; draw();
    } }, icon("search"), testing ? "Testing…" : "Test now");
    unsaved.textContent = dirty() ? "Unsaved changes" : "";
    saveBtn.disabled = !dirty();
    clear(root).append(
      h("a", { class: "back", href: gameHash }, icon("back"), game.name || id),
      h("div", { class: "page-head" },
        h("div", {}, h("h1", {}, "Ready detection"),
          h("div", { class: "sub" }, "How Sunlight knows that ", game.name || id, " is on screen after a launch, so clients reveal the stream at the right time. ",
            def ? "This game uses its provider's settings." : "This game has its own settings.")),
        h("div", { class: "actions" }, testBtn,
          def ? null : h("button", { class: "btn ghost", title: "Forget this game's settings and use the provider's", onclick: async (e) => {
            if (!window.confirm("Use the provider's ready detection for this game?")) return;
            const res = await act(e.currentTarget, () => api("DELETE", base), "Back to the provider's settings");
            if (res) { info = res; cfg = copy(res.default); saved = JSON.stringify(cfg); results = null; draw(); }
          } }, icon("refresh"), "Provider's settings"))),
      general,
      list.length ? h("div", { class: "stack section" }, list) : null,
      addRow ? h("div", { class: "section" }, addRow) : null,
      h("div", { class: "form-actions" }, saveBtn, h("a", { class: "btn", href: gameHash }, dirty() ? "Cancel" : "Back to the game"), h("span", { class: "grow" }), unsaved));
    if (root.isConnected) window.scrollTo(0, y);
  }

  draw();
  return root;
}

// ---------------------------------------------------------------------------
// Game form: games added by hand, and overrides of scanned games

const gameArtFields = ["portrait", "portrait_clean", "hero", "logo", "header"];
const listValue = (v) => (v || []).join(", ");
const parseList = (v) => v.split(",").map((x) => x.trim()).filter(Boolean);

async function viewGameEdit(r) {
  const [providerID, gameID] = r.parts;
  const isNew = !gameID || gameID === "new";
  const p = providerOf(providerID);
  const enc = encodeURIComponent;
  let entry = { name: "" };
  let scanned = null; // the scanned game this entry overrides
  if (!isNew) {
    const g = await api("GET", `/v1/games/${enc(providerID)}/${enc(gameID)}`);
    if (g.library) scanned = g;
    // A scanned game has an entry only once it was edited.
    entry = g.editable ? await api("GET", `/v1/manage/providers/${enc(providerID)}/games/${enc(gameID)}`) : { id: gameID, name: g.name };
  }
  const art = entry.artwork || {};
  const field = (label, input, help) => h("label", { class: "field" }, h("span", {}, label), input, help ? h("small", { class: "muted" }, help) : null);
  const text = (id, value, attrs = {}) => h("input", { type: "text", id: `f-${id}`, value: value || "", ...attrs });
  const f = {
    name: text("name", entry.name, { required: true, placeholder: "Celeste", "data-autofocus": isNew }),
    command: text("command", entry.command, { class: "mono", placeholder: providerID === "custom" ? "/usr/bin/celeste --fullscreen" : "default: the provider command" }),
    shell: h("input", { type: "checkbox", id: "f-shell", checked: entry.shell === undefined ? providerID === "custom" : entry.shell }),
    path: text("path", entry.path, { class: "mono", placeholder: "/path/to/game.file" }),
    working_dir: text("working_dir", entry.working_dir, { class: "mono" }),
    platform: text("platform", entry.platform, { placeholder: "pc, switch, ps2..." }),
    categories: text("categories", listValue(entry.categories), { placeholder: "Platformer, Couch" }),
    tags: text("tags", listValue(entry.tags), { placeholder: "Indie, Pixel art" }),
    description: h("textarea", { id: "f-description", rows: "4" }, entry.description || ""),
    steam_appid: h("input", { type: "number", id: "f-steam_appid", min: "1", value: entry.steam_appid || "" }),
    igdb_id: h("input", { type: "number", id: "f-igdb_id", min: "1", value: entry.igdb_id || "" }),
    steamgriddb_id: h("input", { type: "number", id: "f-steamgriddb_id", min: "1", value: entry.steamgriddb_id || "" }),
    developers: text("developers", listValue(entry.developers), { placeholder: "found automatically when empty" }),
    publishers: text("publishers", listValue(entry.publishers), { placeholder: "found automatically when empty" }),
    release_date: text("release_date", entry.release_date, { placeholder: "2021-10-08" }),
    portrait: text("portrait", art.portrait, { class: "mono", placeholder: "https://... or /home/me/covers/game.png" }),
    portrait_clean: text("portrait_clean", art.portrait_clean, { class: "mono" }),
    hero: text("hero", art.hero, { class: "mono" }),
    logo: text("logo", art.logo, { class: "mono" }),
    header: text("header", art.header, { class: "mono" }),
  };
  const toProvider = r.query.get("back") === "provider";
  const back = toProvider ? `#/provider/${enc(providerID)}` : isNew ? "#/library" : `#/game/${enc(providerID)}/${enc(gameID)}`;
  const mediaHash = isNew ? "" : `#/media/${enc(providerID)}/${enc(gameID)}`;
  const form = h("form", { class: "stack", onsubmit: async (e) => {
    e.preventDefault();
    const body = {
      name: f.name.value.trim(),
      command: f.command.value.trim() || undefined,
      shell: f.shell.checked,
      path: f.path.value.trim() || undefined,
      working_dir: f.working_dir.value.trim() || undefined,
      platform: f.platform.value.trim() || undefined,
      categories: parseList(f.categories.value),
      tags: parseList(f.tags.value),
      description: f.description.value.trim() || undefined,
      steam_appid: Number(f.steam_appid.value) || undefined,
      igdb_id: Number(f.igdb_id.value) || undefined,
      steamgriddb_id: Number(f.steamgriddb_id.value) || undefined,
      developers: parseList(f.developers.value),
      publishers: parseList(f.publishers.value),
      release_date: f.release_date.value.trim() || undefined,
      // Kinds without a field here (icon) are kept as they are.
      artwork: Object.fromEntries(Object.entries({ ...art, ...Object.fromEntries(gameArtFields.map((k) => [k, f[k].value.trim()])) }).filter(([, v]) => v)),
    };
    if (entry.env) body.env = entry.env;
    for (const k of ["categories", "tags", "developers", "publishers"]) if (!body[k].length) delete body[k];
    const url = isNew ? `/v1/manage/providers/${enc(providerID)}/games` : `/v1/manage/providers/${enc(providerID)}/games/${enc(gameID)}`;
    const saved = await act(e.submitter, () => api(isNew ? "POST" : "PUT", url, body), `${body.name} saved`);
    if (saved) { await reloadProviders(); location.hash = toProvider ? back : `#/game/${enc(providerID)}/${enc(saved.id || gameID)}`; }
  } },
  h("div", { class: "panel stack" },
    h("h3", {}, icon("gamepad"), "Game"),
    field("Name", f.name),
    field("Command", f.command, scanned
      ? "Leave empty to keep the provider command."
      : ["Placeholders: ", h("span", { class: "mono" }, "{path} {dir} {stem} {width} {height} {fps} {hdr}"), ". Sunlight stops the game by stopping this process and its children."]),
    h("label", { class: "check small" }, f.shell, h("span", {}, "Run through a shell (allows pipes, variables and ", h("span", { class: "mono" }, "&&"), ")")),
    h("div", { class: "grid-2" }, field("Game file", f.path, "Optional: used by {path} and for local artwork."), field("Working directory", f.working_dir))),
  h("div", { class: "panel stack" },
    h("h3", {}, icon("library"), "Labels"),
    h("div", { class: "grid-2" }, field("Categories", f.categories, "Comma separated."), field("Tags", f.tags, "Comma separated.")),
    h("div", { class: "grid-2" }, field("Platform", f.platform, "Helps find the right game: switch, switch2, ps2, snes..."))),
  h("div", { class: "panel stack" },
    h("h3", {}, icon("info"), "Details"),
    h("p", { class: "muted small" }, "Empty fields are completed automatically: from the Steam store when the name is a Steam game, and from IGDB for every platform once IGDB is set up in Settings. What you type here wins."),
    field("Description", f.description),
    h("div", { class: "grid-2" }, field("Developers", f.developers, "Comma separated."), field("Publishers", f.publishers, "Comma separated.")),
    field("Release date", f.release_date)),
  h("div", { class: "panel stack" },
    h("div", { class: "panel-head" }, h("h3", {}, icon("image"), "Sources and artwork"),
      mediaHash ? h("a", { class: "btn small", href: mediaHash, title: "Search SteamGridDB and IGDB, and pick the images among what they offer" }, icon("image"), "Choose visually") : null),
    h("p", { class: "muted small" }, "When the wrong game (or none) is found. ",
      mediaHash ? "The Artwork page searches them by name and shows their images; a choice made there wins over these fields." : "Once the game is added, its Artwork page searches them by name and shows their images."),
    h("div", { class: "grid-2" },
      field("SteamGridDB id", f.steamgriddb_id, "Artwork: the number in its steamgriddb.com/game/… URL."),
      field("IGDB id", f.igdb_id, "Details: the id shown on its igdb.com page.")),
    field("Steam app id", f.steam_appid, "When the game exists on Steam: store details, and artwork when no SteamGridDB id is set. Not the SteamGridDB id."),
    h("p", { class: "muted small" }, "Image URLs, or absolute paths of images on the PC. Empty fields are filled from SteamGridDB when a key is set."),
    h("div", { class: "grid-2" }, field("Cover (portrait)", f.portrait), field("Cover without logo", f.portrait_clean, "Optional: the cover with no title on it."), field("Background (hero)", f.hero), field("Logo", f.logo), field("Header", f.header))),
  h("div", { class: "form-actions" }, h("button", { class: "btn primary", type: "submit" }, icon("check"), isNew ? "Add game" : "Save"), h("a", { class: "btn", href: back }, "Cancel")));
  return h("div", { class: "page narrow" },
    h("a", { class: "back", href: back }, icon("back"), toProvider ? p.name : isNew ? "Library" : entry.name),
    h("div", { class: "page-head" }, h("div", {}, h("h1", {}, isNew ? "Add a game" : `Edit ${entry.name}`), h("div", { class: "sub" }, p.name))),
    scanned ? h("p", { class: "lead" }, `${entry.name} was found by a folder scan. The values set here override what the scan found; empty fields keep it.`) : null,
    form);
}

// ---------------------------------------------------------------------------
// Providers: declarative definitions (emulators, launchers, scripts)

async function reloadProviders() {
  try { state.providers = (await api("GET", "/v1/providers")).providers; } catch { /* keep the old list */ }
}

async function viewProviders() {
  const r = await api("GET", "/v1/manage/providers");
  const builtin = state.providers.filter((p) => !r.definitions.some((v) => v.definition.id === p.id));
  const card = (v) => {
    const d = v.definition;
    const e = v.effective && v.effective.id ? v.effective : d;
    return h("a", { class: "panel stack provider-card", href: `#/provider/${encodeURIComponent(d.id)}` },
      h("div", { class: "card-title" }, h("span", { class: "provider-icon" }, icon(d.id === "custom" ? "edit" : (e.scan || []).length ? "folder" : "terminal")),
        h("div", {}, h("h3", {}, d.name || d.id), h("div", { class: "small mono" }, d.id))),
      h("div", { class: "chips" },
        h("span", { class: "chip static accent" }, `${v.games} game${v.games === 1 ? "" : "s"}`),
        d.type ? h("span", { class: "chip static" }, d.type) : h("span", { class: "chip static" }, d.id === "custom" ? "manual" : "custom"),
        v.saved ? null : h("span", { class: "chip static" }, d.id === "custom" ? "empty" : "detected, not saved"),
        d.disabled ? h("span", { class: "chip static" }, "disabled") : null),
      e.description ? h("div", { class: "small muted" }, e.description) : null,
      (e.scan || []).length ? h("div", { class: "small mono muted" }, e.scan.map((s) => h("div", {}, s.label ? `${s.label}: ${s.path}` : s.path))) : null,
      v.error ? h("div", { class: "error small" }, v.error) : null,
      (v.warnings || []).map((w) => h("div", { class: "warn small" }, w)));
  };
  return h("div", { class: "page" },
    h("div", { class: "page-head" }, h("h1", {}, "Providers"),
      h("a", { class: "btn primary", href: "#/provider/new" }, icon("plus"), "New provider")),
    h("p", { class: "lead" }, "A provider lists games and starts them: games added by hand, folders of ROMs scanned for an emulator, or anything started by a command. ",
      "Definitions are JSON files in the data directory; an AI assistant can write them through MCP (Settings › AI assistants)."),
    h("div", { class: "quick-add" },
      r.definitions.some((v) => v.definition.id === "custom") ? h("a", { class: "panel quick", href: "#/edit/custom/new?back=provider" },
        h("span", { class: "provider-icon" }, icon("plus")), h("div", {}, h("strong", {}, "Add a game by hand"), h("div", { class: "small muted" }, "A name and the command that starts it"))) : null,
      h("a", { class: "panel quick", href: "#/provider/new" },
        h("span", { class: "provider-icon" }, icon("folder")), h("div", {}, h("strong", {}, "Add an emulator"), h("div", { class: "small muted" }, "A program and its folders of game files"))),
      (r.types || []).map((t) => h("a", { class: "panel quick", href: `#/provider/new?type=${encodeURIComponent(t.name)}`, title: t.description },
        h("span", { class: "provider-icon" }, icon("sparkles")), h("div", {}, h("strong", {}, `Set up ${t.label || t.name}`), h("div", { class: "small muted" }, "Settings found automatically"))))),
    h("h2", {}, "Configured", h("span", { class: "n" }, r.definitions.length)),
    r.definitions.length ? h("div", { class: "grid-3" }, r.definitions.map(card)) : empty("providers", "No provider definition yet."),
    builtin.length ? [h("h2", {}, "Built in"), h("div", { class: "grid-3" }, builtin.map((p) => h("div", { class: "panel stack" },
      h("div", { class: "card-title" }, h("span", { class: "provider-icon" }, icon(p.id === "steam" ? "steam" : "gamepad")),
        h("div", {}, h("h3", {}, p.name), h("div", { class: "small mono" }, p.id))),
      h("div", { class: "chips" }, Object.entries(p.capabilities || {}).filter(([, v]) => v).map(([k]) => h("span", { class: "chip static" }, k))))))] : null);
}

// ---------------------------------------------------------------------------
// Provider settings form. The server describes the form (sections of typed
// fields bound to definition keys); this renders any of them.

const listText = (v) => (Array.isArray(v) ? v.join(", ") : v || "");
const envText = (v) => Object.entries(v || {}).map(([k, x]) => `${k}=${x}`).join("\n");
function parseEnv(text) {
  const out = {};
  for (const line of text.split("\n")) {
    const i = line.indexOf("=");
    if (i > 0) out[line.slice(0, i).trim()] = line.slice(i + 1);
  }
  return out;
}
const slugify = (s) => s.toLowerCase().normalize("NFD").replace(/[\u0300-\u036f]/g, "")
  .replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 32).replace(/-+$/, "");

// formField renders one field bound to obj[fld.key]. eff holds the values
// with the type defaults, shown as placeholders of empty fields.
function formField(fld, obj, eff, opts = {}) {
  const key = fld.key;
  const set = (v) => { if (v === undefined || v === "" || (Array.isArray(v) && !v.length) || (v && typeof v === "object" && !Array.isArray(v) && !Object.keys(v).length)) delete obj[key]; else obj[key] = v; opts.onChange && opts.onChange(key, v); };
  const effVal = eff ? eff[key] : undefined;
  const hint = (shown) => (effVal !== undefined && effVal !== "" && obj[key] === undefined ? `${shown(effVal)}` : fld.placeholder || "");
  const mono = fld.kind === "path" || fld.kind === "command" || fld.kind === "env";
  let input;
  switch (fld.kind) {
    case "bool": {
      const cb = h("input", { type: "checkbox", checked: obj[key] === undefined ? (effVal !== undefined ? Boolean(effVal) : Boolean(fld.default)) : Boolean(obj[key]),
        onchange: (e) => set(e.target.checked) });
      return h("label", { class: `check field-bool${fld.wide ? " wide" : ""}` }, cb, h("span", {}, fld.label, fld.help ? h("small", { class: "muted" }, ` ${fld.help}`) : null));
    }
    case "select":
      input = h("select", { onchange: (e) => set(e.target.value) },
        (fld.options || []).map((o) => h("option", { value: o.value, selected: (obj[key] || "") === o.value }, o.label)));
      break;
    case "textarea":
      input = h("textarea", { rows: "3", placeholder: hint(String), oninput: (e) => set(e.target.value.trim() ? e.target.value : "") }, obj[key] || "");
      break;
    case "env":
      input = h("textarea", { rows: "3", class: "mono", placeholder: hint(envText) || fld.placeholder || "", spellcheck: "false",
        oninput: (e) => set(parseEnv(e.target.value)) }, envText(obj[key]));
      break;
    case "list":
      input = h("input", { type: "text", value: listText(obj[key]), placeholder: hint(listText),
        oninput: (e) => set(parseList(e.target.value)) });
      break;
    default:
      input = h("input", { type: "text", value: obj[key] || "", placeholder: hint(String), spellcheck: mono ? "false" : null,
        required: fld.required && !(opts.saved && fld.read_only_saved), disabled: opts.saved && fld.read_only_saved,
        oninput: (e) => set(e.target.value.trim()) });
  }
  if (mono) input.classList.add("mono");
  if (opts.bind) opts.bind(key, input);
  return h("label", { class: `field${fld.wide || fld.kind === "env" || fld.kind === "textarea" ? " wide" : ""}` },
    h("span", {}, fld.label, fld.required ? h("em", { class: "req" }, " *") : null), input,
    fld.help ? h("small", { class: "muted" }, fld.help) : null);
}

function sectionShell(sec, ...body) {
  const head = [h("h3", {}, icon({ general: "info", launch: "play", scan: "folder", games: "gamepad", labels: "library" }[sec.id] || "settings"), sec.title)];
  if (sec.collapsed) {
    return h("details", { class: "panel form-section" }, h("summary", {}, head), h("div", { class: "stack" }, sec.help ? h("p", { class: "muted small" }, sec.help) : null, body));
  }
  return h("section", { class: "panel stack form-section" }, head, sec.help ? h("p", { class: "muted small" }, sec.help) : null, body);
}

// renderProviderForm renders form for def (edited in place). ctx: {view,
// saved, providerID, effective, onTypeChange}.
function renderProviderForm(form, def, ctx) {
  const enc = encodeURIComponent;
  const eff = ctx.effective || {};
  return h("div", { class: "stack" }, form.sections.map((sec) => {
    if (sec.kind === "fields") {
      let idInput = null, idTouched = Boolean(def.id);
      const onChange = (key, v) => {
        if (key === "type" && ctx.onTypeChange) ctx.onTypeChange(v || "");
        if (key === "id") idTouched = Boolean(v);
        if (key === "name" && !ctx.saved && idInput && !idTouched) { const sl = slugify(v || ""); idInput.value = sl; if (sl) def.id = sl; else delete def.id; }
      };
      const bind = (key, input) => { if (key === "id") idInput = input; };
      const fields = sec.fields.map((f) => formField(f, def, eff, { saved: ctx.saved, onChange, bind }));
      return sectionShell(sec, h("div", { class: "form-grid" }, fields));
    }
    if (sec.kind === "scan") {
      const box = h("div", { class: "stack" });
      const draw = () => {
        clear(box);
        const roots = def.scan || [];
        roots.forEach((root, i) => {
          const effRoot = (eff.scan || [])[i] || {};
          box.append(h("div", { class: "sub-panel stack" },
            h("div", { class: "row spread" }, h("strong", { class: "small" }, root.label || root.path || `Folder ${i + 1}`),
              h("button", { class: "btn small ghost danger", type: "button", onclick: () => { roots.splice(i, 1); if (!roots.length) delete def.scan; draw(); } }, icon("trash"), "Remove")),
            h("div", { class: "form-grid" }, sec.item.map((f) => formField(f, root, effRoot, {})))));
        });
        if (!roots.length && (eff.scan || []).length) {
          box.append(h("div", { class: "sub-panel stack tight" }, h("div", { class: "small muted" }, "Used while no folder is set here:"),
            eff.scan.map((sr) => h("div", { class: "mono small" }, sr.label ? `${sr.label}: ${sr.path}` : sr.path))));
        } else if (!roots.length) {
          box.append(h("div", { class: "muted small" }, "No folder."));
        }
        box.append(h("div", {}, h("button", { class: "btn small", type: "button", onclick: () => { (def.scan = def.scan || []).push({ path: "" }); draw(); } }, icon("plus"), "Add a folder")));
      };
      draw();
      return sectionShell(sec, box);
    }
    if (sec.kind === "games") {
      const pid = ctx.providerID;
      if (!ctx.saved && pid !== "custom") return sectionShell(sec, h("p", { class: "muted small" }, "Save the provider first, then add games here."));
      const games = def.games || [];
      const ids = (ctx.view && ctx.view.entry_ids) || [];
      const add = h("a", { class: "btn primary small", href: `#/edit/${enc(pid)}/new?back=provider` }, icon("plus"), "Add a game");
      const rows = games.map((g, i) => {
        const gid = ids[i] || g.id || "";
        return h("tr", {},
          h("td", {}, h("strong", {}, g.name), g.platform || (g.categories || []).length ? h("div", { class: "small muted" }, [g.platform, ...(g.categories || [])].filter(Boolean).join(" · ")) : null),
          h("td", { class: "small mono muted cmd-cell" }, g.command || g.path || h("span", { class: "muted" }, "provider command")),
          h("td", { class: "actions-cell" }, h("div", { class: "row" },
            h("a", { class: "btn small", href: `#/game/${enc(pid)}/${enc(gid)}`, title: "Open", "aria-label": `Open ${g.name}` }, icon("external")),
            h("a", { class: "btn small", href: `#/edit/${enc(pid)}/${enc(gid)}?back=provider` }, icon("edit"), "Edit"),
            h("button", { class: "btn small danger icon-only", type: "button", title: "Remove", "aria-label": `Remove ${g.name}`, onclick: async (e) => {
              if (!window.confirm(`Remove ${g.name}?`)) return;
              const ok = await act(e.currentTarget, () => api("DELETE", `/v1/manage/providers/${enc(pid)}/games/${enc(gid)}`).then(() => true), `${g.name} removed`);
              if (ok) { await reloadProviders(); route(true); }
            } }, icon("trash")))));
      });
      return sectionShell(sec,
        h("div", { class: "row spread" }, h("span", { class: "small muted" }, games.length ? `${games.length} game${games.length === 1 ? "" : "s"} · saved as soon as you change them` : "Changes here are saved at once."), add),
        rows.length ? (() => { const t = tableIn(["Game", "Command", ""], rows); t.classList.add("games-table"); return t; })() : empty("gamepad", "No game yet. ", h("a", { href: `#/edit/${enc(pid)}/new?back=provider` }, "Add the first one"), "."));
    }
    return null;
  }));
}

async function viewProviderEdit(r) {
  const id = r.parts[0];
  const isNew = !id || id === "new";
  const enc = encodeURIComponent;
  const [list, v] = await Promise.all([
    api("GET", "/v1/manage/providers"),
    isNew ? null : api("GET", `/v1/manage/providers/${enc(id)}`),
  ]);
  const forms = list.forms || {};
  let def = JSON.parse(JSON.stringify(isNew ? {} : v.definition));
  if (isNew) {
    const t = (list.types || []).find((x) => x.name === r.query.get("type"));
    // A known program names itself and brings its command; a plain one
    // starts with the usual "{exe} {path}".
    if (t) { def.type = t.name; if (!(list.definitions || []).some((x) => x.definition.id === t.name)) { def.name = (t.label || t.name).replace(/\s*\(.*\)$/, ""); def.id = t.name; } }
    else def.command = "{exe} {path}";
  }
  let effective = isNew ? {} : v.effective;
  let form = isNew ? forms[def.type || ""] : v.form;
  const manual = id === "custom";
  const formBox = h("div", {});
  const out = h("div", { class: "stack" });
  const editor = h("textarea", { class: "code mono", id: "provider-json", rows: "24", spellcheck: "false" });
  const jsonBox = h("div", { class: "stack hidden" }, h("p", { class: "muted small" }, "The definition as saved in the data directory. Everything the form edits, and more (hidden ids, per-folder labels)."), editor);
  let tab = "form";

  const drawForm = () => {
    clear(formBox).append(form ? renderProviderForm(form, def, {
      view: v, saved: !isNew, providerID: isNew ? def.id : id, effective,
      onTypeChange: (t) => {
        if (t) def.type = t; else delete def.type;
        if (t && def.command === "{exe} {path}") delete def.command; // let the program's command apply
        if (!t && !def.command) def.command = "{exe} {path}";
        if (forms[t || ""]) { form = forms[t || ""]; effective = {}; drawForm(); runPreview(); }
      },
    }) : empty("alert", "This server sent no form: use the JSON tab."));
  };
  // current returns the definition being edited, from the active tab.
  const current = () => {
    if (tab === "json") {
      try { def = JSON.parse(editor.value); } catch (e) { toast(`Invalid JSON: ${e.message}`, "error"); return null; }
    }
    return def;
  };
  const tabs = h("div", { class: "seg tabs", role: "tablist" });
  const setTab = (t) => {
    if (t === tab) return;
    if (t === "form") { if (!current()) return; drawForm(); } else { editor.value = JSON.stringify(def, null, 2); }
    tab = t;
    formBox.classList.toggle("hidden", t !== "form");
    jsonBox.classList.toggle("hidden", t !== "json");
    for (const b of tabs.children) b.classList.toggle("on", b.dataset.tab === t);
  };
  tabs.append(
    h("button", { type: "button", class: "on", "data-tab": "form", onclick: () => setTab("form") }, icon("settings"), " Settings"),
    h("button", { type: "button", "data-tab": "json", onclick: () => setTab("json") }, icon("terminal"), " JSON"));

  const showPreview = (res) => {
    if (res.effective && tab === "form" && JSON.stringify(res.effective) !== JSON.stringify(effective)) {
      effective = res.effective;
      if (!formBox.contains(document.activeElement)) drawForm();
    }
    clear(out).append(h("div", { class: "panel stack" },
      h("div", { class: "row spread" }, h("h3", {}, icon("search"), "Preview"), h("span", { class: "chip static accent" }, `${res.games.length} game${res.games.length === 1 ? "" : "s"}`)),
      (res.warnings || []).map((w) => h("div", { class: "warn small" }, w)),
      res.games.length ? h("div", { class: "preview-list" }, res.games.slice(0, 100).map((g) => h("div", { class: "preview-item" },
        h("strong", {}, g.name),
        [...(g.categories || []), ...(g.tags || [])].length ? h("div", { class: "small muted" }, [...(g.categories || []), ...(g.tags || [])].join(", ")) : null,
        res.commands && res.commands[g.id] ? h("div", { class: "small mono muted" }, res.commands[g.id].join(" ")) : null)))
        : empty("search", "No game found with these settings.")));
  };
  const runPreview = async (btn) => {
    const d = current(); if (!d) return;
    // A new definition may have no id yet: preview it under a stand-in one.
    const res = await act(btn, () => api("POST", "/v1/manage/providers/preview", d.id ? d : { ...d, id: "new-provider" }));
    if (res) showPreview(res);
  };
  const preview = h("button", { class: "btn", type: "button", onclick: (e) => runPreview(e.currentTarget) }, icon("refresh"), "Preview");
  const save = h("button", { class: "btn primary", type: "button", onclick: async (e) => {
    const d = current(); if (!d) return;
    if (!d.id) { toast("Give the provider a name and an id", "error"); return; }
    for (const root of d.scan || []) if (!root.path) { toast("Every folder needs a path", "error"); return; }
    const saved = await act(e.currentTarget, () => api("PUT", `/v1/manage/providers/${enc(d.id)}`, d), `${d.name || d.id} saved`);
    if (saved) {
      await reloadProviders();
      if (saved.error) toast(saved.error, "error");
      if (isNew || d.id !== id) location.hash = `#/provider/${enc(d.id)}`; else route(true);
    }
  } }, icon("check"), isNew ? "Create" : "Save");
  const del = !isNew && v.saved ? h("button", { class: "btn danger", type: "button", onclick: async (e) => {
    const msg = manual ? "Remove all the games added by hand?" : `Delete the provider ${def.name || id}? Its games leave the library; files on disk are not touched.`;
    if (!window.confirm(msg)) return;
    const ok = await act(e.currentTarget, () => api("DELETE", `/v1/manage/providers/${enc(id)}`).then(() => true), "Provider deleted");
    if (ok) { await reloadProviders(); location.hash = "#/providers"; }
  } }, icon("trash"), manual ? "Remove all" : "Delete") : null;

  drawForm();
  if (!manual && (!isNew || def.type)) setTimeout(() => runPreview(), 0);
  const title = isNew ? "New provider" : def.name || (manual ? "Custom games" : id);
  return h("div", { class: "page" },
    h("a", { class: "back", href: "#/providers" }, icon("back"), "Providers"),
    h("div", { class: "page-head" },
      h("div", {}, h("h1", {}, title),
        !isNew ? h("div", { class: "sub" }, `${v.games} game${v.games === 1 ? "" : "s"}${v.saved ? "" : manual ? "" : " · detected, not saved yet"}`) : h("div", { class: "sub" }, "An emulator or launcher, its game folders and the games you add by hand.")),
      tabs),
    v && v.error ? h("div", { class: "panel error" }, v.error) : null,
    h("div", { class: manual ? "narrow" : "game-layout" },
      h("div", { class: "stack" }, formBox, jsonBox,
        h("div", { class: "form-actions" }, save, manual ? null : preview, h("span", { class: "grow" }), del)),
      manual ? null : h("div", { class: "stack side" }, out,
        h("details", { class: "panel format small" }, h("summary", {}, "Command placeholders"),
          h("p", {}, h("span", { class: "mono" }, "{exe}"), " the program, ", h("span", { class: "mono" }, "{path}"), " the game file, ",
            h("span", { class: "mono" }, "{file} {stem} {dir}"), " parts of it, ", h("span", { class: "mono" }, "{name} {id} {platform}"),
            ", and from the Sunshine stream ", h("span", { class: "mono" }, "{width} {height} {fps} {hdr} {resolution}"), ".")))));
}

// ---------------------------------------------------------------------------
// Activity: sessions and downloads

async function viewActivity() {
  const [sess, dls] = await Promise.all([api("GET", "/v1/sessions"), api("GET", "/v1/downloads")]);
  state.sessions = sess.sessions;
  state.downloads = dls.downloads;
  updateCounts();
  const enc = encodeURIComponent;
  // Artwork for the cards: one lookup per running game or download (few).
  const refs = [...sess.sessions.map((s) => [s.provider, s.game_id]), ...dls.downloads.map((d) => [d.provider, d.id])];
  const art = {};
  await Promise.all(refs.map(([pv, id]) => api("GET", `/v1/games/${enc(pv)}/${enc(id)}`)
    .then((g) => { art[`${pv}/${id}`] = g.artwork && (g.artwork.header || g.artwork.hero); }).catch(() => {})));
  const thumb = (key) => {
    const t = h("div", { class: "thumb" });
    if (art[key]) {
      const img = h("img", { src: art[key], alt: "", referrerpolicy: "no-referrer" });
      img.addEventListener("error", () => img.remove());
      t.append(img);
    }
    return t;
  };

  const sessionCards = sess.sessions.map((s) => h("div", { class: "panel session-card" },
    thumb(`${s.provider}/${s.game_id}`),
    h("div", { class: "info stack tight" },
      h("a", { href: `#/game/${enc(s.provider)}/${enc(s.game_id)}` }, s.name),
      h("div", { class: "row small muted" },
        h("span", { class: "row" }, h("span", { class: `status-dot ${s.state === "running" ? "on" : s.state === "orphaned" ? "off" : "wait"}` }), s.state),
        s.stream && s.stream.width ? h("span", {}, `${s.stream.width}×${s.stream.height} @ ${s.stream.fps} fps${s.stream.hdr ? " · HDR" : ""}`) : null,
        h("span", {}, `started ${ago(s.started_at)}`))),
    h("button", { class: "btn danger", onclick: (e) => act(e.currentTarget,
      () => api("POST", `/v1/games/${enc(s.provider)}/${enc(s.game_id)}/stop`), `Stopping ${s.name}`) }, icon("stop", "fill"), "Stop")));

  const dlCards = dls.downloads.map((d) => h("div", { class: "panel session-card" },
    thumb(`${d.provider}/${d.id}`),
    h("div", { class: "info stack tight" },
      h("div", { class: "row spread" },
        h("a", { href: `#/game/${enc(d.provider)}/${enc(d.id)}` }, d.name),
        h("span", { class: `chip static${d.state === "downloading" ? " accent" : ""}` }, icon(d.state === "paused" ? "pause" : "download"), stateLabels[d.state] || d.state)),
      (() => { const b = bar(d.progress.percent); b.setAttribute("data-progress", `${d.provider}/${d.id}`); return b; })(),
      h("div", { class: "row spread small muted" },
        h("span", {}, `${bytes(d.progress.bytes_downloaded)} / ${bytes(d.progress.bytes_total)}`),
        h("span", {}, [d.progress.speed_bps ? `${bytes(d.progress.speed_bps)}/s` : null, d.progress.eta_seconds ? `${duration(d.progress.eta_seconds)} left` : null].filter(Boolean).join(" · "))),
      d.hint ? h("div", { class: "small muted" }, d.hint) : null)));

  return h("div", { class: "page" },
    h("div", { class: "page-head" }, h("div", {}, h("h1", {}, "Activity"), h("div", { class: "sub" }, "Running games and downloads, updated live."))),
    h("h2", {}, "Running", h("span", { class: "n" }, sess.sessions.length)),
    sess.pending ? h("div", { class: "panel pending-banner" }, icon("clock"),
      h("div", {}, h("strong", {}, sess.pending.name), " is waiting for Sunshine: start the Sunlight app in Moonshine or Moonlight.",
        h("div", { class: "muted small" }, `until ${new Date(sess.pending.expires_at).toLocaleTimeString()}`))) : null,
    sessionCards.length ? h("div", { class: "stack" }, sessionCards)
      : empty("gamepad", "No game running. Games start through Sunshine (", h("span", { class: "mono" }, "sunlight launch"), ")."),
    h("h2", {}, "Downloads", h("span", { class: "n" }, dls.downloads.length)),
    dlCards.length ? h("div", { class: "stack" }, dlCards) : empty("download", "No download."));
}

// ---------------------------------------------------------------------------
// Devices: pairings and paired clients

async function viewDevices() {
  const [pairings, clients] = await Promise.all([api("GET", "/v1/manage/pairings"), api("GET", "/v1/manage/clients")]);
  const pending = pairings.pairings.filter((p) => !p.approved);
  state.pendingPairings = pending.length;
  updateCounts();
  const pendingRows = pending.map((p) => {
    const pin = h("input", { type: "text", inputmode: "numeric", class: "pin-input", placeholder: "PIN", maxlength: "8", "aria-label": `PIN shown on ${p.name}` });
    const approve = h("button", { class: "btn small primary", onclick: (e) => {
      if (!/^\d{4,8}$/.test(pin.value)) { toast("Type the 4 to 8 digit PIN shown on the device", "error"); return; }
      act(e.currentTarget, async () => { await api("POST", "/v1/manage/pairings/approve", { pin: pin.value, id: p.id }); route(true); }, `${p.name} is paired`);
    } }, "Approve");
    pin.addEventListener("keydown", (e) => { if (e.key === "Enter") approve.click(); });
    return h("tr", {},
      h("td", {}, h("strong", {}, p.name)),
      h("td", { class: "small mono" }, p.addr),
      h("td", { class: "small muted" }, ago(p.created_at)),
      h("td", { class: "actions-cell" }, h("div", { class: "row" }, pin, approve,
        h("button", { class: "btn small danger", onclick: (e) => act(e.currentTarget, async () => { await api("POST", `/v1/manage/pairings/${encodeURIComponent(p.id)}/deny`); route(true); }, "Request denied") }, "Deny"))));
  });
  const clientRows = clients.clients.map((c) => h("tr", {},
    h("td", {}, h("div", { class: "card-title" }, h("span", { class: "provider-icon" }, icon("devices")), h("strong", {}, c.name))),
    h("td", { class: "small mono" }, c.addr || ""),
    h("td", { class: "small muted" }, new Date(c.created_at).toLocaleDateString()),
    h("td", { class: "small muted" }, c.last_seen ? ago(c.last_seen) : "never"),
    h("td", { class: "actions-cell" }, h("button", { class: "btn small danger", onclick: (e) => {
      if (!window.confirm(`Revoke ${c.name}? It will have to pair again.`)) return;
      act(e.currentTarget, async () => { await api("DELETE", `/v1/manage/clients/${encodeURIComponent(c.id)}`); route(true); }, `${c.name} revoked`);
    } }, "Revoke"))));
  return h("div", { class: "page" },
    h("div", { class: "page-head" }, h("div", {}, h("h1", {}, "Devices"), h("div", { class: "sub" }, "The Moonshine apps allowed to browse and start games."))),
    h("h2", {}, "Pairing requests", h("span", { class: "n" }, pending.length)),
    pendingRows.length ? [h("p", { class: "lead" }, "Moonshine shows a PIN when it asks to pair. Type it here to approve the device."),
      tableIn(["Device", "Address", "Asked", ""], pendingRows)]
      : empty("lock", "No pending request. Moonshine shows a PIN when it asks to pair; approve it here."),
    h("h2", {}, "Paired devices", h("span", { class: "n" }, clients.clients.length)),
    clientRows.length ? tableIn(["Device", "Address", "Paired", "Last seen", ""], clientRows)
      : empty("devices", "No paired device."));
}

// ---------------------------------------------------------------------------
// System

async function viewSystem() {
  const [sys, info] = await Promise.all([api("GET", "/v1/system"), api("GET", "/v1/info")]);
  let sun = null;
  if ((info.features || []).includes("sunshine_restart")) {
    try { sun = await api("GET", "/v1/sunshine?lang=en"); } catch { /* shown as unknown */ }
  }
  const libs = sys.libraries.map((l) => {
    const used = l.total_bytes ? 100 * (1 - l.free_bytes / l.total_bytes) : 0;
    return h("div", { class: "panel stack" },
      h("div", { class: "card-title" }, h("span", { class: "provider-icon" }, icon("disk")),
        h("div", {}, h("div", { class: "mono", title: l.path }, l.path), h("div", { class: "muted small" }, `${providerOf(l.provider).name} · ${l.games} games`))),
      l.error ? h("div", { class: "error small" }, l.error) : [
        bar(used, `progress disk${used > 92 ? " full" : ""}`),
        h("div", { class: "row spread muted small" }, h("span", {}, `${bytes(l.free_bytes)} free`), h("span", {}, `${used.toFixed(0)}% of ${bytes(l.total_bytes)} used`))]);
  });
  const providers = state.providers.map((p) => {
    const caps = Object.entries(p.capabilities || {}).filter(([, v]) => v).map(([k]) => k);
    const status = sys.providers[p.id];
    return h("div", { class: "panel stack" },
      h("div", { class: "card-title" }, h("span", { class: "provider-icon" }, icon(p.id === "steam" ? "steam" : "gamepad")),
        h("div", {}, h("h3", {}, p.name), h("div", { class: "small mono" }, p.id))),
      h("div", { class: "chips" }, caps.map((c) => h("span", { class: "chip static" }, c))),
      status && typeof status === "object" ? h("dl", { class: "kv small" }, Object.entries(status).map(([k, v]) =>
        [h("dt", {}, k.replace(/_/g, " ")), h("dd", {}, typeof v === "object" ? JSON.stringify(v) : String(v))])) : null);
  });
  const stat = (k, v, cls) => h("div", { class: "stat" }, h("span", { class: "k" }, k), h("span", { class: `v ${cls || ""}`.trim() }, v));
  return h("div", { class: "page" },
    h("div", { class: "page-head" }, h("div", {}, h("h1", {}, "System"), h("div", { class: "sub" }, `${sys.name} · up ${duration(sys.uptime_seconds)}`))),
    h("div", { class: "panel stack" },
      h("div", { class: "stats" },
        stat("Name", sys.name), stat("Version", sys.version), stat("API", String(sys.api_version)),
        stat("Platform", sys.platform), stat("Host", sys.hostname), stat("Uptime", duration(sys.uptime_seconds))),
      h("dl", { class: "kv small" }, h("dt", {}, "Server id"), h("dd", { class: "mono" }, sys.id),
        info.fingerprint ? [h("dt", {}, "Certificate"), h("dd", { class: "mono" }, info.fingerprint)] : null)),
    sun ? sunshinePanel(sun) : null,
    h("h2", {}, "Providers", h("span", { class: "n" }, state.providers.length)), h("div", { class: "grid-2" }, providers),
    h("h2", {}, "Libraries", h("span", { class: "n" }, libs.length)), libs.length ? h("div", { class: "grid-2" }, libs) : empty("disk", "No library."));
}

// sunshinePanel shows whether Sunshine works, with a Restart button (never
// while it streams or runs an app: the server refuses then).
function sunshinePanel(sun) {
  const labels = { ok: "Running", unhealthy: "Stuck", down: "Not answering", restarting: "Restarting" };
  const cls = sun.state === "ok" ? "chip static ok" : sun.state === "restarting" ? "chip static warn" : "chip static error";
  const restart = h("button", { class: sun.state === "ok" ? "btn" : "btn primary", disabled: !sun.can_restart, title: sun.can_restart ? "Restart Sunshine" : sun.busy_reason || "",
    onclick: async (e) => {
      if (sun.state === "ok" && !window.confirm("Sunshine works. Restart it anyway?")) return;
      await act(e.currentTarget, () => api("POST", "/v1/sunshine/restart?lang=en"), "Restarting Sunshine…");
      scheduleRefresh(["system"], 300);
    } }, icon("refresh"), "Restart Sunshine");
  return h("div", { class: "panel stack" },
    h("div", { class: "row spread" },
      h("div", { class: "card-title" }, h("span", { class: "provider-icon" }, icon("monitor")),
        h("div", {}, h("h3", {}, "Sunshine"), h("div", { class: "muted small" }, sun.reason))),
      h("div", { class: "row" }, h("span", { class: cls }, labels[sun.state] || sun.state), restart)),
    !sun.can_restart && sun.busy_reason ? h("div", { class: "muted small" }, `Restart unavailable: ${sun.busy_reason}`) : null,
    sun.last_error_at ? h("div", { class: "muted small" }, `Last internal error: ${new Date(sun.last_error_at).toLocaleString()}`) : null);
}

// ---------------------------------------------------------------------------
// Logs

let logsTimer = null;
async function viewLogs() {
  clearTimeout(logsTimer);
  const r = await api("GET", "/v1/manage/logs");
  const box = h("div", { class: "logs mono" }, r.lines.map((l) =>
    h("div", { class: /level=(ERROR)/.test(l) ? "error" : /level=WARN/.test(l) ? "warn" : "" }, l)));
  const auto = h("input", { type: "checkbox", id: "logs-auto", checked: localStorage.getItem("logs-auto") !== "0" });
  auto.addEventListener("change", () => { localStorage.setItem("logs-auto", auto.checked ? "1" : "0"); if (auto.checked) route(true); });
  if (auto.checked) logsTimer = setTimeout(() => { if (state.route && state.route.name === "logs") route(true); }, 3000);
  requestAnimationFrame(() => { box.scrollTop = box.scrollHeight; });
  return h("div", { class: "page" },
    h("div", { class: "page-head" }, h("div", {}, h("h1", {}, "Logs"), h("div", { class: "sub" }, `Last ${r.lines.length} lines`)),
      h("label", { class: "check small muted" }, auto, "Refresh automatically")),
    r.lines.length ? box : empty("terminal", "No log line yet."));
}

// ---------------------------------------------------------------------------
// Settings

async function viewSettings() {
  const r = await api("GET", "/v1/manage/settings");
  const settings = r.settings || {};
  const current = h("input", { type: "password", autocomplete: "current-password", placeholder: "Current password", required: true });
  const next = h("input", { type: "password", autocomplete: "new-password", placeholder: "New password (8+ characters)", minlength: "8", required: true });
  const again = h("input", { type: "password", autocomplete: "new-password", placeholder: "New password again", required: true });
  const form = h("form", { class: "panel stack", onsubmit: async (e) => {
    e.preventDefault();
    if (next.value !== again.value) { toast("The new passwords differ", "error"); return; }
    const ok = await act(e.submitter, () => api("POST", "/v1/web/password", { current: current.value, new: next.value }).then(() => true));
    if (ok) showLogin("Password changed. Log in with the new one.");
  } }, h("h3", {}, icon("lock"), "Web password"), current, next, again, h("div", {}, h("button", { class: "btn primary", type: "submit" }, "Change password")));
  return h("div", { class: "page" },
    h("div", { class: "page-head" }, h("h1", {}, "Settings")),
    h("div", { class: "settings-grid" },
      h("div", { class: "panel stack" },
        h("h3", {}, icon("settings"), "Configuration"),
        h("p", { class: "muted small" }, "Set with flags or SUNLIGHT_* environment variables; restart Sunlight to change them."),
        h("dl", { class: "kv small lines" }, Object.keys(settings).sort().map((k) => {
          const v = settings[k];
          return [h("dt", { class: "mono" }, k), h("dd", { class: v === "" || v === false ? "mono muted" : "mono" }, v === "" ? "—" : v === false ? "no" : v === true ? "yes" : String(v))];
        }))),
      h("div", { class: "stack" }, form,
        h("div", { class: "panel stack" }, h("h3", {}, icon("globe"), "This browser"),
          h("dl", { class: "kv small" }, [["Address", state.session.addr], ["Logged in", new Date(state.session.created_at).toLocaleString()]]
            .map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]))))),
    await servicesPanel(),
    settings.mcp === false ? null : await mcpPanel());
}

// servicesPanel sets the API keys of the artwork and metadata services.
async function servicesPanel() {
  let st;
  try { st = await api("GET", "/v1/manage/services"); } catch (e) {
    if (e.status === 404) return null;
    throw e;
  }
  const status = (fld) => fld.set
    ? h("span", { class: "chip static ok" }, icon("check"), fld.source === "flag" ? `set by the server configuration (${fld.hint})` : `set (${fld.hint})`)
    : h("span", { class: "chip static" }, "not set");
  const fixed = (fld) => fld.source === "flag";
  const secret = (id, fld, placeholder) => h("input", { type: "password", id, autocomplete: "off", placeholder: fld.set ? "Leave empty to keep the current one" : placeholder, disabled: fixed(fld) });
  const sgdb = secret("svc-sgdb", st.steamgriddb_api_key, "SteamGridDB API key");
  const igdbID = h("input", { type: "text", id: "svc-igdb-id", autocomplete: "off", placeholder: "Twitch client id", value: st.igdb_client_id.hint || "", disabled: fixed(st.igdb_client_id) });
  const igdbSecret = secret("svc-igdb-secret", st.igdb_client_secret, "Twitch client secret");
  const save = async (btn, patch, what) => {
    const ok = await act(btn, () => api("PUT", "/v1/manage/services", patch).then(() => true), `${what} saved: artwork and details fill in over the next minutes`);
    if (ok) route(true);
  };
  const link = (href, text) => h("a", { href, target: "_blank", rel: "noopener noreferrer" }, text);
  const remove = (what, patch) => h("button", { class: "btn small danger", type: "button", onclick: (e) => {
    if (window.confirm(`Remove the ${what} credentials?`)) save(e.currentTarget, patch, what);
  } }, "Remove");
  return h("div", { class: "panel stack services section" },
    h("h3", {}, icon("sparkles"), "Artwork and metadata"),
    h("p", { class: "small muted" }, "Games that do not come from Steam (games added by hand, emulators) get their covers from SteamGridDB, and their description, developers, publishers, release date, genres and screenshots from IGDB. ",
      "Without IGDB, Sunlight still uses the Steam store for games whose name is a Steam game. Keys are checked before they are saved, and kept on the PC only."),
    h("div", { class: "grid-2" },
      h("form", { class: "stack sub-panel", onsubmit: (e) => {
        e.preventDefault();
        if (!sgdb.value.trim()) { toast("Paste the SteamGridDB API key", "error"); return; }
        save(e.submitter, { steamgriddb_api_key: sgdb.value.trim() }, "SteamGridDB key");
      } },
      h("div", { class: "row spread" }, h("strong", {}, "SteamGridDB"), status(st.steamgriddb_api_key)),
      h("p", { class: "small muted" }, "Covers, backgrounds and logos for every game. Free: log in on SteamGridDB, then ",
        link("https://www.steamgriddb.com/profile/preferences/api", "Preferences › API"), " › Generate API key."),
      fixed(st.steamgriddb_api_key) ? h("p", { class: "small muted" }, "Set with --steamgriddb-api-key or SUNLIGHT_STEAMGRIDDB_API_KEY: change it there.") : [
        sgdb, h("div", { class: "row" }, h("button", { class: "btn primary", type: "submit" }, "Save"),
          st.steamgriddb_api_key.set ? remove("SteamGridDB", { steamgriddb_api_key: "" }) : null)]),
      h("form", { class: "stack sub-panel", onsubmit: (e) => {
        e.preventDefault();
        const patch = {};
        if (!fixed(st.igdb_client_id)) patch.igdb_client_id = igdbID.value.trim();
        if (igdbSecret.value.trim()) patch.igdb_client_secret = igdbSecret.value.trim();
        else if (!st.igdb_client_secret.set) { toast("Paste the Twitch client secret", "error"); return; }
        save(e.submitter, patch, "IGDB credentials");
      } },
      h("div", { class: "row spread" }, h("strong", {}, "IGDB"), status(st.igdb_client_secret.set && st.igdb_client_id.set ? st.igdb_client_secret : { set: false })),
      h("p", { class: "small muted" }, "Details for every platform (Switch, PlayStation, retro consoles). Free with a Twitch account: in the ",
        link("https://dev.twitch.tv/console/apps/create", "Twitch developer console"),
        ", register an application (any name, OAuth redirect ", h("span", { class: "mono" }, "http://localhost"), ", category Application Integration, client type Confidential), then copy its Client ID and generate a New Secret."),
      fixed(st.igdb_client_id) && fixed(st.igdb_client_secret) ? h("p", { class: "small muted" }, "Set with --igdb-client-id and --igdb-client-secret: change them there.") : [
        igdbID, igdbSecret, h("div", { class: "row" }, h("button", { class: "btn primary", type: "submit" }, "Save"),
          st.igdb_client_id.set && !fixed(st.igdb_client_id) ? remove("IGDB", { igdb_client_id: "", igdb_client_secret: "" }) : null)])));
}

// mcpPanel manages the tokens of AI assistants (MCP clients).
async function mcpPanel() {
  let tokens, httpPort;
  try { ({ tokens, http_port: httpPort } = await api("GET", "/v1/manage/mcp-tokens")); } catch (e) {
    if (e.status === 404) return null; // MCP disabled
    throw e;
  }
  const info = await api("GET", "/v1/info").catch(() => ({}));
  const host = location.host;
  const httpURL = httpPort ? `http://${location.hostname}:${httpPort}/mcp` : null;
  const shown = h("div", { class: "stack" });
  const snippet = (title, code) => h("div", { class: "stack" }, h("div", { class: "small" }, title),
    h("div", { class: "row snippet" }, h("pre", { class: "mono small code" }, code),
      h("button", { class: "btn small", type: "button", onclick: () => navigator.clipboard.writeText(code).then(() => toast("Copied", "ok"), () => toast("Copy failed", "error")) }, icon("copy"), "Copy")));
  const name = h("input", { type: "text", placeholder: "Name (e.g. Claude on my laptop)", maxlength: "60" });
  const create = h("form", { class: "row", onsubmit: async (e) => {
    e.preventDefault();
    const res = await act(e.submitter, () => api("POST", "/v1/manage/mcp-tokens", { name: name.value.trim() || "AI assistant" }), "Token created");
    if (!res) return;
    const fp = res.fingerprint || info.fingerprint || "<fingerprint>";
    const auth = `Authorization: Bearer ${res.secret}`;
    clear(shown).append(h("div", { class: "panel stack highlight" },
      h("strong", {}, `Token for ${res.token.name}: copy it now, it is not shown again.`),
      snippet("Token", res.secret),
      httpURL ? [
        snippet("Claude Code:", `claude mcp add --transport http sunlight ${httpURL} --header "${auth}"`),
        snippet("Other MCP clients (Claude Desktop, Cursor, VS Code...), Streamable HTTP:",
          JSON.stringify({ mcpServers: { sunlight: { type: "http", url: httpURL, headers: { Authorization: `Bearer ${res.secret}` } } } }, null, 2)),
      ] : null,
      h("details", {}, h("summary", { class: "small" }, "Encrypted alternatives (HTTPS with the self-signed certificate)"),
        h("div", { class: "stack" },
          snippet("Through the sunlight binary on the client machine, which checks the certificate fingerprint:",
            `claude mcp add sunlight -- sunlight mcp --url https://${host} --token ${res.secret} --fingerprint ${fp}`),
          snippet("Clients that accept this certificate:", `URL: https://${host}/mcp\nHeader: ${auth}`)))));
    name.value = "";
    rows.replaceWith(rows = tokenTable((await api("GET", "/v1/manage/mcp-tokens")).tokens));
  } }, name, h("button", { class: "btn primary", type: "submit" }, icon("key"), "Create token"));
  const tokenTable = (list) => list.length ? tableIn(["Name", "Created", "Last used", ""],
    list.map((t) => h("tr", {},
      h("td", {}, h("strong", {}, t.name)),
      h("td", { class: "small muted" }, new Date(t.created_at).toLocaleDateString()),
      h("td", { class: "small muted" }, t.last_used ? ago(t.last_used) : "never"),
      h("td", { class: "actions-cell" }, h("button", { class: "btn small danger", onclick: (e) => {
        if (!window.confirm(`Revoke the token ${t.name}? The assistant using it loses access.`)) return;
        act(e.currentTarget, async () => { await api("DELETE", `/v1/manage/mcp-tokens/${encodeURIComponent(t.id)}`); route(true); }, "Token revoked");
      } }, "Revoke")))))
    : empty("key", "No token.");
  let rows = tokenTable(tokens);
  return h("div", { class: "panel stack mcp section" },
    h("h3", {}, icon("sparkles"), "AI assistants (MCP)"),
    h("p", { class: "small muted" }, "Sunlight is an MCP server: an AI assistant can list and start games, add games by hand and write providers for emulators. ",
      "A token gives full control of Sunlight, and the providers it writes run commands on this PC: only give it to assistants you trust."),
    httpURL ? h("dl", { class: "kv small" }, h("dt", {}, "Endpoint"), h("dd", { class: "mono" }, httpURL),
      h("dt", {}, "Transport"), h("dd", {}, "Streamable HTTP, bearer token (plain HTTP on the LAN: the token is not encrypted on the network)")) : null,
    snippet("On the PC, or over SSH, no token is needed:", "claude mcp add sunlight -- ssh user@pc sunlight mcp"),
    create, shown, rows);
}

start();
