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
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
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
  const t = h("div", { class: `toast ${kind}` }, message);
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
  h("h1", {}, "Sunlight"),
  h("p", { class: "muted small" }, "Enter the web password. It was printed in the logs on the first start; ",
    h("span", { class: "mono" }, "sunlight web reset-password"), " on the PC sets a new one."),
  pw, err, btn);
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
    h("a", { href: `#/${id}`, "data-nav": id }, h("span", {}, label), h("span", { class: "count hidden", "data-count": id }))));
  const logout = h("button", { class: "btn link", onclick: async () => {
    await api("POST", "/v1/web/logout").catch(() => {});
    showLogin();
  } }, "Log out");
  app.append(h("div", { class: "shell" },
    h("aside", { class: "sidebar" },
      h("div", { class: "brand" }, h("img", { src: "/assets/icon.svg", alt: "" }), "Sunlight"),
      nav, h("div", { class: "grow" }), logout),
    h("main", { class: "main", id: "view" })));
  updateCounts();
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
  const es = new EventSource("/v1/events");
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
  es.onerror = () => {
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
    const section = { game: "library", edit: "library", provider: "providers" }[r.name] || r.name;
    a.classList.toggle("active", a.dataset.nav === section);
  }
  const view = document.getElementById("view");
  if (!view) return;
  const views = { library: viewLibrary, game: viewGame, edit: viewGameEdit, providers: viewProviders, provider: viewProviderEdit,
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
    clear(view).append(h("div", { class: "empty" }, e.message));
  }
}

window.addEventListener("hashchange", () => route());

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
  const search = h("input", {
    type: "search", id: "library-search", placeholder: "Search games", value: q.get("q") || "",
    oninput: (e) => { clearTimeout(searchTimer); searchTimer = setTimeout(() => setOne("q", e.target.value.trim()), 300); },
  });
  const providerSelect = h("select", { onchange: (e) => setOne("provider", e.target.value), "aria-label": "Provider" },
    h("option", { value: "" }, "All providers"),
    state.providers.map((p) => h("option", { value: p.id, selected: q.get("provider") === p.id }, p.name)));
  const installedSelect = h("select", { onchange: (e) => setOne("installed", e.target.value), "aria-label": "Installed" },
    h("option", { value: "" }, "Installed and not installed"),
    h("option", { value: "true", selected: q.get("installed") === "true" }, "Installed"),
    h("option", { value: "false", selected: q.get("installed") === "false" }, "Not installed"));
  const refresh = h("button", { class: "btn", title: "Rescan the libraries and query the owned games again", onclick: (e) =>
    act(e.currentTarget, async () => { await api("GET", "/v1/games?refresh=true"); route(true); }, "Library refreshed") }, "Refresh");
  const add = state.providers.some((p) => p.id === "custom")
    ? h("a", { class: "btn primary", href: "#/edit/custom/new", title: "Add a game by hand: a name and the command that starts it" }, "+ Add game")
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
    return h("div", {},
      h("div", { class: "chips-label" }, label),
      h("div", { class: "chips" }, shown.map((c) => {
        const on = selected.some((s) => s.toLowerCase() === c.name.toLowerCase());
        return h("button", { class: `chip${on ? " on" : ""}`, onclick: () => toggle(key, c.name), "aria-pressed": String(on) },
          c.name, c.count ? h("span", { class: "n" }, c.count) : null);
      }), more));
  };

  const grid = games.length
    ? h("div", { class: "library" }, games.map(gameCard))
    : h("div", { class: "empty" }, "No game matches these filters.");

  return h("div", {},
    h("div", { class: "page-head" }, h("h1", {}, "Library"), h("span", { class: "muted" }, `${games.length} games`)),
    h("div", { class: "toolbar" }, search, providerSelect, installedSelect, refresh, add),
    chipRow("Categories", "category", facets.categories, 12),
    chipRow("Tags", "tag", facets.tags, 12),
    grid);
}

function gameCard(g) {
  const dl = state.downloads.find((d) => d.provider === g.provider && d.id === g.id);
  const progress = dl ? dl.progress : g.progress;
  const cover = h("div", { class: "cover" });
  const fallback = h("div", { class: "fallback" }, g.name);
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
    actions.append(h("button", { class: "btn primary", onclick: (e) => act(e.currentTarget, () => api("POST", `${base}/launch`),
      (res) => `${g.name} is queued: start the “${res.sunshine_app}” app in Moonshine or Moonlight within 2 minutes`) }, "▶ Launch"));
  }
  if (caps.stop && g.running) {
    actions.append(h("button", { class: "btn danger solid", onclick: (e) => act(e.currentTarget, () => api("POST", `${base}/stop`), `Stopping ${g.name}`) }, "■ Stop"));
  }
  if (caps.install && !g.installed && !dl) {
    actions.append(h("button", { class: "btn primary", onclick: (e) => act(e.currentTarget, () => api("POST", `${base}/install`), `Install of ${g.name} requested`) }, "Install"));
  }
  if (caps.install && g.installed && !g.running) {
    actions.append(h("button", { class: "btn danger", onclick: (e) => {
      if (!window.confirm(`Uninstall ${g.name}? Steam may ask for a confirmation on the PC.`)) return;
      act(e.currentTarget, () => api("POST", `${base}/uninstall`), `Uninstall of ${g.name} requested`);
    } }, "Uninstall"));
  }
  if (caps.edit) {
    // A game found by a folder scan has a library; it can be hidden, and
    // edited through an entry that overrides what the scan found.
    const scanned = Boolean(g.library);
    actions.append(h("a", { class: "btn", href: `#/edit/${encodeURIComponent(g.provider)}/${encodeURIComponent(g.id)}`,
      title: scanned ? "Override the name, artwork, labels or command of this scanned game" : "Change this game" }, "Edit"));
    actions.append(h("button", { class: "btn danger", onclick: async (e) => {
      const what = scanned ? `Hide ${g.name}? The file stays on disk; remove its id from "hidden" in the provider definition to show it again.` : `Remove ${g.name} from ${p.name}?`;
      if (!window.confirm(what)) return;
      const ok = await act(e.currentTarget, () => api("DELETE", `/v1/manage/providers/${encodeURIComponent(g.provider)}/games/${encodeURIComponent(g.id)}`).then(() => true),
        scanned ? `${g.name} hidden` : `${g.name} removed`);
      if (ok) location.hash = "#/library";
    } }, scanned ? "Hide" : "Remove"));
  }

  const heroImg = g.artwork && (g.artwork.hero || g.artwork.header);
  const hero = h("div", { class: "hero" });
  if (heroImg) {
    const img = h("img", { class: "bg", src: heroImg, alt: "", referrerpolicy: "no-referrer" });
    img.addEventListener("error", () => img.remove());
    hero.append(img);
  }
  const title = g.artwork && g.artwork.logo
    ? (() => { const l = h("img", { class: "logo", src: g.artwork.logo, alt: g.name, referrerpolicy: "no-referrer" });
      l.addEventListener("error", () => l.replaceWith(h("h1", {}, g.name))); return l; })()
    : h("h1", {}, g.name);
  hero.append(h("div", { class: "over" }, title, actions));

  const download = dl || (g.progress && g.state !== "installed" ? { progress: g.progress, state: g.state } : null);
  const downloadPanel = download ? h("div", { class: "panel stack" },
    h("div", { class: "row spread" }, h("strong", {}, stateLabels[download.state] || download.state),
      h("span", { class: "muted small" }, `${bytes(download.progress.bytes_downloaded)} / ${bytes(download.progress.bytes_total)}`,
        download.progress.speed_bps ? ` · ${bytes(download.progress.speed_bps)}/s` : "",
        download.progress.eta_seconds ? ` · ${duration(download.progress.eta_seconds)} left` : "")),
    (() => { const b = bar(download.progress.percent); b.setAttribute("data-progress", `${g.provider}/${g.id}`); return b; })(),
    download.hint ? h("div", { class: "small muted" }, download.hint) : null) : null;

  const chips = (items) => items && items.length ? h("div", { class: "chips" }, items.map((t) => h("span", { class: "chip static" }, t))) : null;
  const libLink = (key, value) => h("a", { class: "chip", href: `#/library?${new URLSearchParams([[key, value]])}` }, value);

  const main = h("div", { class: "stack" },
    downloadPanel,
    d.short_description ? h("p", {}, h("strong", {}, d.short_description)) : null,
    d.description ? h("div", { class: "description" }, d.description) : h("p", { class: "muted" }, caps.metadata ? "No description available." : `${p.name} provides no description.`),
    d.screenshots && d.screenshots.length ? h("div", {}, h("h2", {}, "Screenshots"),
      h("div", { class: "shots" }, d.screenshots.slice(0, 12).map((s) =>
        h("a", { href: s.full, target: "_blank", rel: "noopener noreferrer" }, h("img", { src: s.thumbnail || s.full, alt: "", loading: "lazy", referrerpolicy: "no-referrer" }))))) : null,
    d.movies && d.movies.find((m) => m.mp4) ? h("div", {}, h("h2", {}, "Trailer"), (() => {
      const m = d.movies.find((x) => x.mp4);
      const v = h("video", { controls: true, preload: "none", poster: m.thumbnail || null, src: m.mp4 });
      v.style.width = "100%"; v.style.borderRadius = "10px";
      return v;
    })()) : d.movies && d.movies.find((m) => m.youtube) ? h("div", {}, h("h2", {}, "Videos"),
      h("div", { class: "shots" }, d.movies.filter((m) => m.youtube).slice(0, 6).map((m) =>
        h("a", { class: "video", href: `https://www.youtube.com/watch?v=${encodeURIComponent(m.youtube)}`, target: "_blank", rel: "noopener noreferrer", title: m.name || "Video" },
          h("img", { src: m.thumbnail, alt: "", loading: "lazy", referrerpolicy: "no-referrer" }), h("span", { class: "play" }, "▶"))))) : null);

  const facts = [
    ["Provider", p.name],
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
    ["Folder", g.install_dir],
    ["Id", `${g.provider}/${g.id}`],
  ].filter(([, v]) => v);

  const side = h("div", { class: "stack" },
    g.artwork && g.artwork.portrait ? h("img", { class: "side-cover", src: g.artwork.portrait, alt: "", referrerpolicy: "no-referrer" }) : null,
    h("div", { class: "panel" }, h("dl", { class: "kv" }, facts.map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]))),
    g.categories && g.categories.length ? h("div", {}, h("div", { class: "chips-label" }, "Categories"), h("div", { class: "chips" }, g.categories.map((c) => libLink("category", c)))) : null,
    g.tags && g.tags.length ? h("div", {}, h("div", { class: "chips-label" }, "Tags"), h("div", { class: "chips" }, g.tags.map((t) => libLink("tag", t)))) : null,
    d.website || d.url ? h("div", { class: "row" },
      d.website ? h("a", { class: "btn small", href: d.website, target: "_blank", rel: "noopener noreferrer" }, "Website") : null,
      d.url ? h("a", { class: "btn small", href: d.url, target: "_blank", rel: "noopener noreferrer" }, sourceName(d.url)) : null) : null,
    d.source && d.source !== "custom" ? h("div", { class: "small muted" }, "Details from ", d.source.split("+").filter((x) => x !== "custom").map((x) => sourceLabels[x] || x).join(" and ")) : null,
    !g.tags && d.features ? chips(d.features) : null);

  return h("div", {},
    h("a", { class: "back", href: "#/library" }, "← Library"),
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
// Game form: games added by hand, and overrides of scanned games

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
    developers: text("developers", listValue(entry.developers), { placeholder: "found automatically when empty" }),
    publishers: text("publishers", listValue(entry.publishers), { placeholder: "found automatically when empty" }),
    release_date: text("release_date", entry.release_date, { placeholder: "2021-10-08" }),
    portrait: text("portrait", art.portrait, { class: "mono", placeholder: "https://... or /home/me/covers/game.png" }),
    hero: text("hero", art.hero, { class: "mono" }),
    logo: text("logo", art.logo, { class: "mono" }),
    header: text("header", art.header, { class: "mono" }),
  };
  const back = isNew ? "#/library" : `#/game/${enc(providerID)}/${enc(gameID)}`;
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
      developers: parseList(f.developers.value),
      publishers: parseList(f.publishers.value),
      release_date: f.release_date.value.trim() || undefined,
      artwork: Object.fromEntries(["portrait", "hero", "logo", "header"].map((k) => [k, f[k].value.trim()]).filter(([, v]) => v)),
    };
    if (entry.env) body.env = entry.env;
    for (const k of ["categories", "tags", "developers", "publishers"]) if (!body[k].length) delete body[k];
    const url = isNew ? `/v1/manage/providers/${enc(providerID)}/games` : `/v1/manage/providers/${enc(providerID)}/games/${enc(gameID)}`;
    const saved = await act(e.submitter, () => api(isNew ? "POST" : "PUT", url, body), `${body.name} saved`);
    if (saved) location.hash = `#/game/${enc(providerID)}/${enc(saved.id || gameID)}`;
  } },
  h("div", { class: "panel stack" },
    h("h3", {}, "Game"),
    field("Name", f.name),
    field("Command", f.command, scanned
      ? "Leave empty to keep the provider command."
      : ["Placeholders: ", h("span", { class: "mono" }, "{path} {dir} {stem} {width} {height} {fps} {hdr}"), ". Sunlight stops the game by stopping this process and its children."]),
    h("label", { class: "row small" }, f.shell, h("span", {}, "Run through a shell (allows pipes, variables and ", h("span", { class: "mono" }, "&&"), ")")),
    h("div", { class: "grid-2" }, field("Game file", f.path, "Optional: used by {path} and for local artwork."), field("Working directory", f.working_dir))),
  h("div", { class: "panel stack" },
    h("h3", {}, "Labels"),
    h("div", { class: "grid-2" }, field("Categories", f.categories, "Comma separated."), field("Tags", f.tags, "Comma separated.")),
    h("div", { class: "grid-2" }, field("Platform", f.platform, "Helps find the right game: switch, switch2, ps2, snes..."))),
  h("div", { class: "panel stack" },
    h("h3", {}, "Details"),
    h("p", { class: "muted small" }, "Empty fields are completed automatically: from the Steam store when the name is a Steam game, and from IGDB for every platform once IGDB is set up in Settings. What you type here wins."),
    field("Description", f.description),
    h("div", { class: "grid-2" }, field("Developers", f.developers, "Comma separated."), field("Publishers", f.publishers, "Comma separated.")),
    h("div", { class: "grid-2" }, field("Release date", f.release_date),
      field("IGDB id", f.igdb_id, "When the wrong game (or none) is found: the id shown on its igdb.com page.")),
    field("Steam app id", f.steam_appid, "When the game exists on Steam: exact artwork and store details."),
    h("p", { class: "muted small" }, "Image URLs, or absolute paths of images on the PC. Empty fields are filled from SteamGridDB when a key is set."),
    h("div", { class: "grid-2" }, field("Cover (portrait)", f.portrait), field("Background (hero)", f.hero), field("Logo", f.logo), field("Header", f.header))),
  h("div", { class: "row" }, h("button", { class: "btn primary", type: "submit" }, isNew ? "Add game" : "Save"), h("a", { class: "btn", href: back }, "Cancel")));
  return h("div", { class: "narrow" },
    h("a", { class: "back", href: back }, isNew ? "← Library" : `← ${entry.name}`),
    h("div", { class: "page-head" }, h("h1", {}, isNew ? "Add a game" : `Edit ${entry.name}`), h("span", { class: "muted" }, p.name)),
    scanned ? h("p", { class: "muted small" }, `${entry.name} was found by a folder scan. The values set here override what the scan found; empty fields keep it.`) : null,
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
      h("div", { class: "row spread" }, h("h3", {}, d.name || d.id), h("span", { class: "muted small mono" }, d.id)),
      h("div", { class: "chips" },
        d.type ? h("span", { class: "chip static" }, d.type) : h("span", { class: "chip static" }, d.id === "custom" ? "manual" : "custom"),
        h("span", { class: "chip static" }, `${v.games} games`),
        v.saved ? null : h("span", { class: "chip static" }, d.id === "custom" ? "empty" : "detected, not saved"),
        d.disabled ? h("span", { class: "chip static" }, "disabled") : null),
      e.description ? h("div", { class: "small muted" }, e.description) : null,
      (e.scan || []).length ? h("div", { class: "small mono muted" }, e.scan.map((s) => h("div", {}, s.label ? `${s.label}: ${s.path}` : s.path))) : null,
      v.error ? h("div", { class: "error small" }, v.error) : null,
      (v.warnings || []).map((w) => h("div", { class: "warn small" }, w)));
  };
  return h("div", {},
    h("div", { class: "page-head" }, h("h1", {}, "Providers"),
      h("a", { class: "btn primary", href: "#/provider/new" }, "+ New provider")),
    h("p", { class: "muted small" }, "A provider lists games and starts them: games added by hand, folders of ROMs scanned for an emulator, or anything started by a command. ",
      "Definitions are JSON files in the data directory; an AI assistant can write them through MCP (Settings › AI assistants)."),
    h("div", { class: "grid-2" }, r.definitions.map(card)),
    builtin.length ? [h("h2", {}, "Built in"), h("div", { class: "grid-2" }, builtin.map((p) => h("div", { class: "panel stack" },
      h("div", { class: "row spread" }, h("h3", {}, p.name), h("span", { class: "muted small mono" }, p.id)),
      h("div", { class: "chips" }, Object.entries(p.capabilities || {}).filter(([, v]) => v).map(([k]) => h("span", { class: "chip static" }, k))))))] : null);
}

const providerTemplate = {
  id: "my-emulator",
  name: "My emulator",
  executable: "/usr/bin/my-emulator",
  command: "{exe} --fullscreen {path}",
  scan: [{ path: "/mnt/roms/console", label: "Console", extensions: [".iso", ".chd"], clean_names: true }],
};

async function viewProviderEdit(r) {
  const id = r.parts[0];
  const isNew = !id || id === "new";
  const [list, v] = await Promise.all([
    api("GET", "/v1/manage/providers"),
    isNew ? null : api("GET", `/v1/manage/providers/${encodeURIComponent(id)}`),
  ]);
  const def = isNew ? providerTemplate : v.definition;
  const editor = h("textarea", { class: "code mono", id: "provider-json", rows: "22", spellcheck: "false" }, JSON.stringify(def, null, 2));
  const out = h("div", { class: "stack" });
  const parse = () => {
    try { return JSON.parse(editor.value); } catch (e) { toast(`Invalid JSON: ${e.message}`, "error"); return null; }
  };
  const showPreview = (res) => {
    clear(out).append(h("div", { class: "panel stack" },
      h("div", { class: "row spread" }, h("h3", {}, "Preview"), h("span", { class: "muted small" }, `${res.games.length} games`)),
      (res.warnings || []).map((w) => h("div", { class: "warn small" }, w)),
      res.games.length ? h("div", { class: "table-wrap" }, h("table", {}, h("thead", {}, h("tr", {}, ["Game", "Labels", "Command"].map((t) => h("th", {}, t)))),
        h("tbody", {}, res.games.slice(0, 200).map((g) => h("tr", {},
          h("td", {}, h("strong", {}, g.name), h("div", { class: "small muted mono" }, g.id)),
          h("td", { class: "small" }, [...(g.categories || []), ...(g.tags || [])].join(", ")),
          h("td", { class: "small mono" }, res.commands && res.commands[g.id] ? res.commands[g.id].join(" ") : ""))))))
        : h("div", { class: "empty" }, "No game found."),
      res.effective && def.type ? h("details", {}, h("summary", { class: "small" }, "Definition with the defaults of the type"),
        h("pre", { class: "mono small code" }, JSON.stringify(res.effective, null, 2))) : null));
  };
  const preview = h("button", { class: "btn", type: "button", onclick: async (e) => {
    const d = parse(); if (!d) return;
    const res = await act(e.currentTarget, () => api("POST", "/v1/manage/providers/preview", d));
    if (res) showPreview(res);
  } }, "Preview");
  const save = h("button", { class: "btn primary", type: "button", onclick: async (e) => {
    const d = parse(); if (!d) return;
    if (!d.id) { toast("The definition needs an id", "error"); return; }
    const saved = await act(e.currentTarget, () => api("PUT", `/v1/manage/providers/${encodeURIComponent(d.id)}`, d), `${d.name || d.id} saved`);
    if (saved) {
      await reloadProviders();
      if (saved.error) toast(saved.error, "error");
      if (isNew || d.id !== id) location.hash = `#/provider/${encodeURIComponent(d.id)}`; else route(true);
    }
  } }, "Save");
  const del = !isNew && v.saved ? h("button", { class: "btn danger", type: "button", onclick: async (e) => {
    const msg = id === "custom" ? "Remove all the games added by hand?" : `Delete the provider ${def.name || id}? Its games leave the library; files on disk are not touched.`;
    if (!window.confirm(msg)) return;
    const ok = await act(e.currentTarget, () => api("DELETE", `/v1/manage/providers/${encodeURIComponent(id)}`).then(() => true), "Provider deleted");
    if (ok) { await reloadProviders(); location.hash = "#/providers"; }
  } }, "Delete") : null;
  const types = (list.types || []).map((t) => h("li", {}, h("span", { class: "mono" }, `"type": "${t.name}"`), ` — ${t.description}`));
  if (!isNew) setTimeout(() => preview.click(), 0);
  return h("div", {},
    h("a", { class: "back", href: "#/providers" }, "← Providers"),
    h("div", { class: "page-head" }, h("h1", {}, isNew ? "New provider" : def.name || id),
      !isNew ? h("span", { class: "muted" }, `${v.games} games${v.saved ? "" : " · not saved yet"}`) : null),
    v && v.error ? h("div", { class: "panel error" }, v.error) : null,
    h("div", { class: "game-layout" },
      h("div", { class: "stack" }, editor, h("div", { class: "row" }, preview, save, del), out),
      h("div", { class: "stack small" },
        h("div", { class: "panel stack" }, h("h3", {}, "Format"),
          h("p", {}, h("span", { class: "mono" }, "command"), " starts a game. Placeholders: ",
            h("span", { class: "mono" }, "{exe} {path} {file} {stem} {dir} {name} {id} {platform}"), " and the stream values ",
            h("span", { class: "mono" }, "{width} {height} {fps} {hdr} {resolution}"), "."),
          h("p", {}, h("span", { class: "mono" }, "scan"), " lists folders: ", h("span", { class: "mono" }, "path, label, extensions, recursive, exclude, clean_names, skip_updates, categories, tags"), "."),
          h("p", {}, h("span", { class: "mono" }, "games"), " lists games by hand; an entry with the id of a scanned game overrides it. ",
            h("span", { class: "mono" }, "hidden"), " lists ids not shown."),
          h("p", {}, h("span", { class: "mono" }, "shell: true"), " runs commands with sh -c (cmd /C on Windows)."),
          types.length ? [h("p", {}, "Types with built-in defaults (executable, folders, playtime):"), h("ul", {}, types)] : null,
          h("p", { class: "muted" }, "The full reference is the provider_format tool of the MCP server.")))));
}

// ---------------------------------------------------------------------------
// Activity: sessions and downloads

async function viewActivity() {
  const [sess, dls] = await Promise.all([api("GET", "/v1/sessions"), api("GET", "/v1/downloads")]);
  state.sessions = sess.sessions;
  state.downloads = dls.downloads;
  updateCounts();
  const sessionRows = sess.sessions.map((s) => h("tr", {},
    h("td", {}, h("a", { href: `#/game/${encodeURIComponent(s.provider)}/${encodeURIComponent(s.game_id)}` }, s.name)),
    h("td", {}, h("span", { class: `status-dot ${s.state === "running" ? "on" : s.state === "orphaned" ? "off" : ""}` }), s.state),
    h("td", { class: "small" }, s.stream && s.stream.width ? `${s.stream.width}×${s.stream.height} @ ${s.stream.fps} fps${s.stream.hdr ? " · HDR" : ""}` : "—"),
    h("td", { class: "small muted" }, ago(s.started_at)),
    h("td", {}, h("button", { class: "btn small danger", onclick: (e) => act(e.currentTarget,
      () => api("POST", `/v1/games/${encodeURIComponent(s.provider)}/${encodeURIComponent(s.game_id)}/stop`), `Stopping ${s.name}`) }, "Stop"))));
  const dlRows = dls.downloads.map((d) => h("tr", {},
    h("td", {}, h("a", { href: `#/game/${encodeURIComponent(d.provider)}/${encodeURIComponent(d.id)}` }, d.name),
      d.hint ? h("div", { class: "small muted" }, d.hint) : null),
    h("td", {}, stateLabels[d.state] || d.state),
    h("td", { class: "small" }, (() => { const b = bar(d.progress.percent); b.setAttribute("data-progress", `${d.provider}/${d.id}`); b.style.minWidth = "160px"; return b; })(),
      h("div", { class: "muted" }, `${bytes(d.progress.bytes_downloaded)} / ${bytes(d.progress.bytes_total)}`)),
    h("td", { class: "small" }, d.progress.speed_bps ? `${bytes(d.progress.speed_bps)}/s` : "—"),
    h("td", { class: "small" }, d.progress.eta_seconds ? duration(d.progress.eta_seconds) : "—")));
  return h("div", {},
    h("div", { class: "page-head" }, h("h1", {}, "Activity")),
    h("h2", {}, "Running games"),
    sess.pending ? h("div", { class: "panel row spread" },
      h("span", {}, h("strong", {}, sess.pending.name), " is waiting for Sunshine: start the Sunlight app in Moonshine or Moonlight."),
      h("span", { class: "muted small" }, `until ${new Date(sess.pending.expires_at).toLocaleTimeString()}`)) : null,
    sessionRows.length ? h("table", {}, h("thead", {}, h("tr", {}, ["Game", "State", "Stream", "Started", ""].map((t) => h("th", {}, t)))), h("tbody", {}, sessionRows))
      : h("div", { class: "empty" }, "No game running. Games start through Sunshine (sunlight launch)."),
    h("h2", {}, "Downloads"),
    dlRows.length ? h("table", {}, h("thead", {}, h("tr", {}, ["Game", "State", "Progress", "Speed", "Remaining"].map((t) => h("th", {}, t)))), h("tbody", {}, dlRows))
      : h("div", { class: "empty" }, "No download."));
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
      h("td", {}, h("div", { class: "row" }, pin, approve,
        h("button", { class: "btn small danger", onclick: (e) => act(e.currentTarget, async () => { await api("POST", `/v1/manage/pairings/${encodeURIComponent(p.id)}/deny`); route(true); }, "Request denied") }, "Deny"))));
  });
  const clientRows = clients.clients.map((c) => h("tr", {},
    h("td", {}, h("strong", {}, c.name)),
    h("td", { class: "small mono" }, c.addr || ""),
    h("td", { class: "small muted" }, new Date(c.created_at).toLocaleDateString()),
    h("td", { class: "small muted" }, c.last_seen ? ago(c.last_seen) : "never"),
    h("td", {}, h("button", { class: "btn small danger", onclick: (e) => {
      if (!window.confirm(`Revoke ${c.name}? It will have to pair again.`)) return;
      act(e.currentTarget, async () => { await api("DELETE", `/v1/manage/clients/${encodeURIComponent(c.id)}`); route(true); }, `${c.name} revoked`);
    } }, "Revoke"))));
  return h("div", {},
    h("div", { class: "page-head" }, h("h1", {}, "Devices")),
    h("h2", {}, "Pairing requests"),
    h("p", { class: "muted small" }, "Moonshine shows a PIN when it asks to pair. Type it here to approve the device."),
    pendingRows.length ? h("table", {}, h("thead", {}, h("tr", {}, ["Device", "Address", "Asked", ""].map((t) => h("th", {}, t)))), h("tbody", {}, pendingRows))
      : h("div", { class: "empty" }, "No pending request."),
    h("h2", {}, "Paired devices"),
    clientRows.length ? h("table", {}, h("thead", {}, h("tr", {}, ["Device", "Address", "Paired", "Last seen", ""].map((t) => h("th", {}, t)))), h("tbody", {}, clientRows))
      : h("div", { class: "empty" }, "No paired device."));
}

// ---------------------------------------------------------------------------
// System

async function viewSystem() {
  const [sys, info] = await Promise.all([api("GET", "/v1/system"), api("GET", "/v1/info")]);
  const libs = sys.libraries.map((l) => {
    const used = l.total_bytes ? 100 * (1 - l.free_bytes / l.total_bytes) : 0;
    return h("div", { class: "panel stack" },
      h("div", { class: "row spread" }, h("strong", { class: "mono" }, l.path), h("span", { class: "muted small" }, `${providerOf(l.provider).name} · ${l.games} games`)),
      l.error ? h("div", { class: "error small" }, l.error) : [
        bar(used, `progress disk${used > 92 ? " full" : ""}`),
        h("div", { class: "muted small" }, `${bytes(l.free_bytes)} free of ${bytes(l.total_bytes)}`)]);
  });
  const providers = state.providers.map((p) => {
    const caps = Object.entries(p.capabilities || {}).filter(([, v]) => v).map(([k]) => k);
    const status = sys.providers[p.id];
    return h("div", { class: "panel stack" },
      h("div", { class: "row spread" }, h("h3", {}, p.name), h("span", { class: "muted small mono" }, p.id)),
      h("div", { class: "chips" }, caps.map((c) => h("span", { class: "chip static" }, c))),
      status && typeof status === "object" ? h("dl", { class: "kv small" }, Object.entries(status).map(([k, v]) =>
        [h("dt", {}, k.replace(/_/g, " ")), h("dd", {}, typeof v === "object" ? JSON.stringify(v) : String(v))])) : null);
  });
  return h("div", {},
    h("div", { class: "page-head" }, h("h1", {}, "System")),
    h("div", { class: "panel" }, h("dl", { class: "kv" },
      [["Name", sys.name], ["Version", `${sys.version} (API ${sys.api_version})`], ["Platform", sys.platform],
        ["Host", sys.hostname], ["Uptime", duration(sys.uptime_seconds)], ["Server id", sys.id]]
        .map(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]),
      info.fingerprint ? [h("dt", {}, "Certificate"), h("dd", { class: "mono" }, info.fingerprint)] : null)),
    h("h2", {}, "Providers"), h("div", { class: "grid-2" }, providers),
    h("h2", {}, "Libraries"), libs.length ? h("div", { class: "grid-2" }, libs) : h("div", { class: "empty" }, "No library."));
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
  return h("div", {},
    h("div", { class: "page-head" }, h("h1", {}, "Logs"),
      h("label", { class: "row small muted" }, auto, "Refresh automatically")),
    r.lines.length ? box : h("div", { class: "empty" }, "No log line yet."));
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
  } }, h("h3", {}, "Web password"), current, next, again, h("div", {}, h("button", { class: "btn primary", type: "submit" }, "Change password")));
  return h("div", {},
    h("div", { class: "page-head" }, h("h1", {}, "Settings")),
    h("div", { class: "grid-2" },
      h("div", { class: "panel stack" },
        h("h3", {}, "Configuration"),
        h("p", { class: "muted small" }, "Set with flags or SUNLIGHT_* environment variables; restart Sunlight to change them."),
        h("dl", { class: "kv small" }, Object.keys(settings).sort().map((k) => {
          const v = settings[k];
          return [h("dt", {}, k), h("dd", { class: "mono" }, v === "" ? "—" : v === false ? "no" : v === true ? "yes" : String(v))];
        }))),
      h("div", { class: "stack" }, form,
        h("div", { class: "panel stack" }, h("h3", {}, "This browser"),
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
    ? h("span", { class: "chip static ok" }, fld.source === "flag" ? `set by the server configuration (${fld.hint})` : `set (${fld.hint})`)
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
  return h("div", { class: "panel stack services" },
    h("h3", {}, "Artwork and metadata"),
    h("p", { class: "small muted" }, "Games that do not come from Steam (games added by hand, emulators) get their covers from SteamGridDB, and their description, developers, publishers, release date, genres and screenshots from IGDB. ",
      "Without IGDB, Sunlight still uses the Steam store for games whose name is a Steam game. Keys are checked before they are saved, and kept on the PC only."),
    h("div", { class: "grid-2" },
      h("form", { class: "stack", onsubmit: (e) => {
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
      h("form", { class: "stack", onsubmit: (e) => {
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
      h("button", { class: "btn small", type: "button", onclick: () => navigator.clipboard.writeText(code).then(() => toast("Copied", "ok"), () => toast("Copy failed", "error")) }, "Copy")));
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
  } }, name, h("button", { class: "btn primary", type: "submit" }, "Create token"));
  const tokenTable = (list) => list.length ? h("table", {}, h("thead", {}, h("tr", {}, ["Name", "Created", "Last used", ""].map((t) => h("th", {}, t)))),
    h("tbody", {}, list.map((t) => h("tr", {},
      h("td", {}, h("strong", {}, t.name)),
      h("td", { class: "small muted" }, new Date(t.created_at).toLocaleDateString()),
      h("td", { class: "small muted" }, t.last_used ? ago(t.last_used) : "never"),
      h("td", {}, h("button", { class: "btn small danger", onclick: (e) => {
        if (!window.confirm(`Revoke the token ${t.name}? The assistant using it loses access.`)) return;
        act(e.currentTarget, async () => { await api("DELETE", `/v1/manage/mcp-tokens/${encodeURIComponent(t.id)}`); route(true); }, "Token revoked");
      } }, "Revoke"))))))
    : h("div", { class: "empty" }, "No token.");
  let rows = tokenTable(tokens);
  return h("div", { class: "panel stack mcp" },
    h("h3", {}, "AI assistants (MCP)"),
    h("p", { class: "small muted" }, "Sunlight is an MCP server: an AI assistant can list and start games, add games by hand and write providers for emulators. ",
      "A token gives full control of Sunlight, and the providers it writes run commands on this PC: only give it to assistants you trust."),
    httpURL ? h("dl", { class: "kv small" }, h("dt", {}, "Endpoint"), h("dd", { class: "mono" }, httpURL),
      h("dt", {}, "Transport"), h("dd", {}, "Streamable HTTP, bearer token (plain HTTP on the LAN: the token is not encrypted on the network)")) : null,
    snippet("On the PC, or over SSH, no token is needed:", "claude mcp add sunlight -- ssh user@pc sunlight mcp"),
    create, shown, rows);
}

start();
