// What every screen shares: painting, writing texts and talking to trun.

// --- Painting ----------------------------------------------------------------------------
// Each screen returns what is seen; `paint` changes only what is different, so neither the focus
// nor what is being typed is lost. Every text goes in as text: never as HTML.

const SVG = 'http://www.w3.org/2000/svg';

export function h(tag, props, ...children) {
  const kids = [];
  const add = k => {
    if (Array.isArray(k)) k.forEach(add);
    else if (typeof k === 'string' || typeof k === 'number') k !== '' && kids.push({ text: String(k) });
    else if (k) kids.push(k);
  };
  children.forEach(add);
  return { tag, props: props || {}, kids, key: props?.key };
}

function create(v, svg) {
  if (v.text !== undefined) return v.el = document.createTextNode(v.text);
  svg ||= v.tag === 'svg';
  const el = v.el = svg ? document.createElementNS(SVG, v.tag) : document.createElement(v.tag);
  for (const k in v.props) put(el, k, v.props[k], undefined);
  for (const k of v.kids) el.appendChild(create(k, svg));
  v.props.onCreate?.(el);
  return el;
}

function put(el, k, v, before) {
  if (k === 'key' || k === 'onCreate' || v === before && k !== 'checked' && k !== 'value' && k !== 'style') return;
  if (k.startsWith('on')) el[k] = v || null;
  else if (k === 'value') {
    if (v !== before || el !== document.activeElement) if (el.value !== String(v)) el.value = v;
  } else if (k === 'checked') el.checked !== !!v && (el.checked = !!v);
  else if (k === 'style') {
    for (const p in before || {}) if (!(p in (v || {}))) el.style.removeProperty(p);
    for (const p in v || {}) if (v[p] !== before?.[p]) el.style.setProperty(p, v[p]);
  } else if (k.startsWith('aria-') || k === 'tabindex') v == null ? el.removeAttribute(k) : el.setAttribute(k, v);
  else if (v == null || v === false) el.removeAttribute(k);
  else el.setAttribute(k, v === true ? '' : v);
}

const same = (a, b) => a.tag === b.tag && a.key === b.key;

function change(a, b, svg) {
  const el = b.el = a.el;
  if (b.text !== undefined) {
    if (a.text !== b.text) el.data = b.text;
    return;
  }
  svg ||= b.tag === 'svg';
  for (const k in a.props) if (!(k in b.props)) put(el, k, undefined, a.props[k]);
  changeKids(el, a.kids, b.kids, svg);
  for (const k in b.props) put(el, k, b.props[k], a.props[k]); // afterwards: a <select> needs its options
}

function changeKids(el, before, now, svg) {
  const free = new Set(before);
  const keyed = new Map(before.filter(v => v.key !== undefined).map(v => [v.key, v]));
  let i = 0, place = el.firstChild;
  for (const v of now) {
    let a;
    if (v.key !== undefined) a = keyed.get(v.key);
    else {
      while (i < before.length && (!free.has(before[i]) || before[i].key !== undefined)) i++;
      a = before[i];
    }
    if (a && free.has(a) && same(a, v)) {
      free.delete(a);
      change(a, v, svg);
    } else create(v, svg);
    if (v.el === place) place = place.nextSibling;
    else el.insertBefore(v.el, place);
  }
  for (const v of free) if (v.el.parentNode === el) el.removeChild(v.el);
}

const painted = new WeakMap();
export function paint(el, ...vs) {
  const v = h('x', null, ...vs), focus = document.activeElement;
  changeKids(el, painted.get(el) || [], v.kids, false);
  painted.set(el, v.kids);
  if (focus && focus !== document.activeElement && focus.isConnected) focus.focus({ preventScroll: true });
  if (wanted === null && (!focus || focus === document.body || focus.isConnected)) return;
  const id = wanted;
  wanted = null;
  queueMicrotask(() => { // after whoever asks for it on being created
    if (id === null && document.activeElement !== document.body) return;
    const x = id && document.getElementById(id);
    (x || document.querySelector('h1'))?.focus({ preventScroll: !x });
  });
}

// focusOn says where the focus goes on painting: to whatever has that id or, if it is not there,
// to the title. It also goes to the title, unasked, if what had it disappears (R-19).
let wanted = null;
export const focusOn = (id = '') => { wanted = id; };

// --- Pieces ------------------------------------------------------------------------------

export const STROKES = {
  good: 'M4 10.5l4 4 8-9', bad: 'M5 5l10 10M15 5L5 15', notice: 'M10 4v7.5M10 15.5v.1', up: 'M10 16V4M5 9l5-5 5 5', down: 'M10 4v12M5 11l5 5 5-5',
};
export const stroke = (n, t = 20, says, cls) => h('svg', { width: t, height: t, viewBox: '0 0 20 20', class: cls, ...(says ? { role: 'img', 'aria-label': says } : { 'aria-hidden': 'true' }) },
  h('path', { d: STROKES[n], fill: 'none', stroke: 'currentColor', 'stroke-width': 1.7, 'stroke-linecap': 'round', 'stroke-linejoin': 'round' }));

export const T = 'M9 3H14.75V20.2A3.3 3.3 0 0 0 18.05 23.5H23V29H18A9 9 0 0 1 9 20V15H2V9.5H9Z';

export function button(text, onclick, cls = '', props) {
  return h('button', { type: 'button', class: `button ${cls}`, onclick, ...props }, text);
}
export const link = (text, href, cls = '', props) => h('a', { href, class: `button ${cls}`, ...props }, text);

export function headline(a, b, ...right) {
  right = right.flat().filter(Boolean);
  return h('div', { class: 'headline' }, h('h1', { tabindex: '-1' }, a, b && h('span', null, ' ', b)), right.length > 0 && h('div', { class: 'actions' }, right));
}

export function section(id, title, body, right, cls = '') {
  return h('section', { 'aria-labelledby': id, class: `section ${cls}`, key: id }, h('div', { class: 'head' }, h('h2', { id }, title), right), body);
}

export const square = (color, cls = '') => h('span', { 'aria-hidden': 'true', class: `square ${cls}`, style: { '--c': color } });

export function selector(name, options, now, choose) {
  return h('div', { role: 'group', 'aria-label': name, class: 'selector' },
    options.map(([k, t]) => h('button', { type: 'button', key: k, 'aria-pressed': String(k === now), onclick: () => choose(k) }, t)));
}

export function copy(text, label = 'Copy') {
  return h('button', { type: 'button', class: 'button', onclick: e => toClipboard(text, e.currentTarget, label) }, label);
}
async function toClipboard(text, el, before) {
  try {
    await navigator.clipboard.writeText(text);
    el.textContent = 'Copied';
    announce('Copied');
  } catch {
    el.textContent = 'Could not copy';
  }
  setTimeout(() => el.isConnected && (el.textContent = before), 1600);
}

// announce tells something to whoever uses a screen reader.
export function announce(t) {
  const d = document.getElementById('announcer');
  d.textContent = '';
  setTimeout(() => d.textContent = t, 30);
}

// --- Texts (8.1) -------------------------------------------------------------------------

export const decimal = (x, d = 1) => x.toFixed(d);
export const thousands = n => n.toLocaleString('en');
const two = n => String(n).padStart(2, '0');
export const count = (n, one, many) => `${thousands(n)} ${n === 1 ? one : many}`;
export function lasts(ms) {
  ms = Math.max(0, ms);
  const s = ms / 1000;
  if (s < 10) return `${decimal(Math.floor(s * 10) / 10).replace('.0', '')} s`;
  if (s < 60) return `${Math.floor(s)} s`;
  if (s < 3600) return `${Math.floor(s / 60)} m ${two(Math.floor(s) % 60)} s`;
  return `${Math.floor(s / 3600)} h ${two(Math.floor(s / 60) % 60)} m`;
}
// elapsed is the same for something that goes on: without tenths that dance.
export const elapsed = ms => ms < 60000 ? `${Math.floor(Math.max(0, ms) / 1000)} s` : lasts(ms);
export const hour = t => new Date(t).toLocaleTimeString('en', { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
export const date = t => new Date(t).toLocaleDateString('en', { day: 'numeric', month: 'long' });
export const isToday = t => new Date(t).toDateString() === new Date().toDateString();
export const when = t => isToday(t) ? hour(t) : new Date(t).toLocaleDateString('en', { day: 'numeric', month: 'short' });
export const since = t => isToday(t) ? hour(t) : `${date(t)} at ${hour(t)}`;
// day is the same with its name if it is near, also one to come.
export function day(t) {
  const n = Math.round((new Date(t).setHours(0, 0, 0, 0) - new Date().setHours(0, 0, 0, 0)) / 864e5), near = { '-1': 'Yesterday', 0: 'Today', 1: 'Tomorrow' }[n];
  return near ? `${near}, ${hour(t)}` : `${date(t)}, ${hour(t)}`;
}
export const list = xs => xs.length < 2 ? xs.join('') : `${xs.slice(0, -1).join(', ')} and ${xs.at(-1)}`;
// withCommands shows as code what goes between backticks.
export const withCommands = s => s.split('`').map((x, i) => i % 2 ? h('code', { class: 'mono' }, x) : x);
export const upper = s => s && !/^trun\b/.test(s) ? s[0].toUpperCase() + s.slice(1) : s;
export const stop = s => !s || /[.!?…]$/.test(s) ? s : s + '.';

export const who = t => t.worktree && !t.loose ? `${t.repo}@${t.worktree}` : t.repo;
// whatItDoes: the runner, or build and script when they say more than the program.
export function whatItDoes(t) {
  if (t.loose) return t.runner ? `${t.runner}, no project` : 'no project';
  return t.runner;
}
export const pathOf = t => `/jobs/${encodeURIComponent(t.from)}/${t.id}`;

// --- Talking to trun -----------------------------------------------------------------------

const STORED = 'trun.key', BEFORE = 'trun.llave'; // the second, of a version that spoke Spanish
export const token = {
  get: () => { try { return localStorage.getItem(STORED) || localStorage.getItem(BEFORE); } catch { return null; } },
  set: v => { try { v ? localStorage.setItem(STORED, v) : localStorage.removeItem(STORED); localStorage.removeItem(BEFORE); } catch { /* without storage there is no session */ } },
};
export const isToken = k => k === STORED || k === BEFORE;

export class Failure extends Error {
  constructor(state, code, text) { super(text); this.state = state; this.code = code; }
}
let onLost = () => {};
export const ifLost = f => onLost = f;
export const leave = () => onLost();

const SILENT = 'trun does not answer. It may be starting.';
export async function api(path, method = 'GET', body, options) {
  const k = token.get();
  let r;
  if (live.snapshot && !live.connected) throw new Failure(0, 'no_trun', SILENT); // the token does not go to whoever takes its port
  try {
    r = await fetch('/api' + path, { method, headers: { ...(k && { 'X-Trun-Session': k }), ...(body !== undefined && { 'Content-Type': 'application/json' }) },
      body: body === undefined ? undefined : JSON.stringify(body), ...options });
  } catch (e) {
    if (e.name === 'AbortError') throw e;
    throw new Failure(0, 'no_trun', SILENT);
  }
  if (r.status === 204) return null;
  const b = await r.json().catch(() => ({}));
  if (r.ok) return b;
  if (r.status === 401 && token.get() === k) onLost();
  throw new Failure(r.status, b.code, b.error || `Error ${r.status}`);
}
export const post = (path, body = {}) => api(path, 'POST', body);

// --- What is known now -----------------------------------------------------------------------

export const live = { snapshot: null, connected: false, error: '', link: null, chunks: new Map() };
let paintAgain = () => {};
export const onRepaint = f => paintAgain = f;
export const repaint = () => paintAgain();

export const machine = k => live.snapshot?.peers.find(m => m.key === k);
export const nameOf = (k, otherwise = 'another machine') => machine(k)?.name || otherwise;
export const color = t => {
  const c = t.loose ? undefined : live.snapshot?.colours[t.project];
  return c === undefined ? 'var(--grey)' : `var(--p${c % 8})`;
};

// attempt does something and, if it fails, says so on the screen.
export async function attempt(f, place) {
  place.error = '';
  repaint();
  try {
    return await f();
  } catch (e) {
    if (e.name !== 'AbortError') {
      place.error = stop(upper(e.message));
      announce(place.error);
    }
  } finally {
    repaint();
  }
}
// Cancelling a job takes as long as it takes to stop: until then, it is said to be under way.
const cancelled = new Map();
export const cancelling = (from, id) => Date.now() - (cancelled.get(`${from}/${id}`) || 0) < 30000;
export const cancel = (from, id, place) => attempt(async () => {
  cancelled.set(`${from}/${id}`, Date.now());
  try {
    await post(`/jobs/${encodeURIComponent(from)}/${id}/cancel`);
    announce('Cancelling');
  } catch (e) {
    cancelled.delete(`${from}/${id}`);
    throw e;
  }
}, place);
export const wentWrong = place => place.error && h('p', { class: 'bad', role: 'alert' }, place.error);

export function go(to, props) {
  dispatchEvent(new CustomEvent('go', { detail: { to, ...props } }));
}
