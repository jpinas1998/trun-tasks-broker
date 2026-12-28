// Starts the panel: the session, the connection, the addresses and what surrounds each screen.
import { h, paint, button, link, headline, stroke, T, token, isToken, ifLost, api, post, live, onRepaint, color, copy, machine, wentWrong, attempt, go, focusOn } from '/base.js';
import { Connection } from '/connection.js';
import { now } from '/now.js';
import { history as historyScreen } from '/history.js';
import { waits } from '/split.js';
import { job } from '/job.js';
import { machines } from '/machines.js';
import { machine as oneMachine } from '/machine.js';
import { settings } from '/settings.js';
import { link as linking } from '/link.js';

const ROUTES = [
  [/^\/$/, now, 'Now'],
  [/^\/history$/, historyScreen, 'History'],
  [/^\/history\/waits$/, waits, 'History'],
  [/^\/jobs\/([^/]+)\/(\d+)$/, job, 'Now'],
  [/^\/machines$/, machines, 'Machines'],
  [/^\/machines\/([^/]+)$/, oneMachine, 'Machines'],
  [/^\/settings$/, settings, 'Settings'],
  [/^\/link$/, linking, 'Machines'],
];
const SECTIONS = [['Now', '/'], ['History', '/history'], ['Machines', '/machines'], ['Settings', '/settings']];

let screen = null, section = '', inside = false, why = '';
const version = document.documentElement.dataset.version;

// --- The connection --------------------------------------------------------------------------

let send = () => {};
const listeners = new Map(); // live outputs of this tab
let next = 0;

function receive(event, data) {
  if (event === 'state') {
    live.snapshot = data;
    if (data.version !== version) return renew(data.version);
  } else if (event === 'link.update') live.link = data;
  else if (event === 'connection') {
    live.connected = data.up;
    if (data.reason === 'no_session') return outside();
    if (data.up) for (const f of listeners.values()) f({ fails: true }); // the earlier one was cut off: let it be asked for again
  } else if (event === 'job.output') return listeners.get(data.n)?.(data);
  else return screen?.passes?.(event, data);
  screen?.changes?.(event);
  render();
}

// renew: trun has been updated, and this page is from the previous version.
function renew(v) {
  try {
    if (sessionStorage.getItem('trun.version') === v) return render();
    sessionStorage.setItem('trun.version', v);
  } catch { return render(); }
  location.reload();
}

function connect() {
  if (window.SharedWorker) {
    const w = new SharedWorker(`/worker.js?v=${encodeURIComponent(version)}`, { type: 'module', name: 'trun ' + version });
    w.port.onmessage = ({ data: m }) => receive(m.event, m.data);
    w.port.start();
    send = m => w.port.postMessage(m);
    w.onerror = alone; // it could not be loaded
    addEventListener('pagehide', () => send({ bye: true }));
    addEventListener('pageshow', e => e.persisted && inside && send({ token: token.get() }));
  } else alone();
}

function alone() {
  const c = new Connection(receive);
  send = m => {
    if (m.token) c.open(m.token);
    if (m.follow) c.ask('follow', m.follow).then(good => good || receive('job.output', { n: m.follow.n, fails: true }));
    if (m.unfollow) c.ask('unfollow', { n: m.unfollow });
    if (m.bye) c.close();
  };
  if (inside) send({ token: token.get() });
}

// listen follows the output of a running job. It returns how to stop.
export function listen(peer, id, since, f) {
  const n = `${Math.random().toString(36).slice(2)}.${++next}`;
  listeners.set(n, f);
  send({ follow: { n, peer, id, since } });
  return () => { if (listeners.delete(n)) send({ unfollow: n }); };
}

// --- The session -----------------------------------------------------------------------------

async function enter() {
  const m = /^#c=(\w+)$/.exec(location.hash);
  if (m) {
    history.replaceState(null, '', location.pathname + location.search); // it must not stay in the history
    try {
      token.set((await post('/session', { code: m[1] })).key);
    } catch (e) {
      if (!token.get()) why = e.state === 401 ? 'That link has already been used or has expired.' : e.message;
    }
  }
  if (!token.get()) return outside();
  inside = true;
  send({ token: token.get() });
  route();
}

function outside() {
  inside = false;
  token.set(null);
  send({ bye: true });
  live.snapshot = null;
  screen?.closes?.();
  screen = null;
  render();
}
ifLost(outside);
addEventListener('storage', e => { // getting in or out in one tab holds for all of them
  if (e.key !== null && !isToken(e.key)) return;
  if (!token.get()) outside();
  else if (!inside) enter();
});

// --- The addresses ---------------------------------------------------------------------------

let height = null; // the one the page is left at on painting

function route({ focus = false, y = null } = {}) {
  screen?.closes?.();
  screen = null;
  for (const [r, create, s] of ROUTES) {
    const m = r.exec(location.pathname);
    if (!m) continue;
    section = s;
    screen = create(...m.slice(1).map(decodeURIComponent));
    break;
  }
  screen ||= nothing;
  notices.error = '';
  height = y;
  if (focus) focusOn();
  render();
}
const nothing = { view: () => [headline('There is nothing here.', 'That address does not exist.'), h('div', { class: 'foot' }, link('Go to Now', '/', 'primary'))], title: () => 'Not found', cls: 'short' };

// "Back" leaves the screen as it was, its height too.
history.scrollRestoration = 'manual';
addEventListener('popstate', e => {
  if (!inside) return;
  live.back = true;
  route({ focus: true, y: e.state?.y || 0 });
  live.back = false;
});
addEventListener('go', ({ detail: { to, replaces } }) => {
  if (to === location.pathname + location.search) return;
  if (!replaces) history.replaceState({ y: scrollY }, '');
  history[replaces ? 'replaceState' : 'pushState'](null, '', to);
  route({ focus: true, y: 0 });
});
document.addEventListener('click', e => {
  const a = e.target.closest?.('a[href]');
  if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || a.target || a.origin !== location.origin || a.hasAttribute('download') || a.getAttribute('href').startsWith('#')) return;
  e.preventDefault();
  go(a.pathname + a.search);
});

// --- What surrounds --------------------------------------------------------------------------

// The piece of the logo: in the colour of the project that started the last one (R-20).
function piece() {
  if (inside && !live.connected && live.snapshot) return 'var(--red)';
  const ts = (live.snapshot?.jobs || []).filter(t => t.state !== 'queued').sort((a, b) => (a.started_at || a.queued_at) < (b.started_at || b.queued_at) ? 1 : -1);
  return ts.length ? color(ts[0]) : 'var(--border)';
}

const header = () => h('header', { class: 'header' },
  h('a', { href: '/', class: 'brand', 'aria-label': 'trun, go to Now' }, h('span', { class: 'wordmark', 'aria-hidden': 'true' },
    h('svg', { width: 28, height: 28, viewBox: '0 0 32 32' }, h('path', { d: T, fill: 'currentColor' }), h('rect', { x: 19.5, y: 7, width: 8, height: 8, rx: 1.9, style: { fill: piece() } })), h('span', null, 'run'))),
  h('nav', { 'aria-label': 'Sections', class: 'sections' }, SECTIONS.map(([t, a]) => h('a', { href: a, key: t, 'aria-current': section === t && inside ? (location.pathname === a ? 'page' : 'true') : null }, t))));

let drawn = '';
function icon() {
  const light = !matchMedia('(prefers-color-scheme: dark)').matches, e = getComputedStyle(document.documentElement);
  const v = piece(), c = e.getPropertyValue(v.slice(4, -1)).trim();
  const d = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><path d="${T}" fill="${light ? '#17171A' : '#F4F4F2'}"/><rect x="19.5" y="7" width="8" height="8" rx="1.9" fill="${c}"/></svg>`;
  if (d !== drawn) document.getElementById('icon').href = 'data:image/svg+xml,' + encodeURIComponent(drawn = d);
}

// Notices come out one at a time, the most serious first (R-18).
const notices = { error: '' };
function strip() {
  if (!live.connected && (live.snapshot || lost)) return notice({ text: 'There is no connection with trun', detail: 'It may be starting. It is tried again every 2 seconds.' }, [], true);
  const as = (live.snapshot?.notices || []).filter(a => a.kind !== 'config' || location.pathname !== '/settings'), a = as[0]; // Settings already says it
  if (!a) return null;
  const does = f => () => attempt(f, notices);
  const close = does(() => post(`/notices/${encodeURIComponent(a.id)}/close`));
  const what = {
    linked: () => [button('It wasn\'t me', does(() => post('/link/undo', { id: a.union })))],
    request: () => [button('Accept', does(() => post('/link/answer', { id: a.id, yes: true }))), button('No', does(() => post('/link/answer', { id: a.id, yes: false })))],
    down: () => [a.job ? link('See the job', '/jobs/' + a.job) : link('See the history', '/history')],
    version: () => [!machine(a.peer)?.updating && button('Update it', does(() => post(`/machines/${a.peer}/update`)))],
    nobody: () => [link('See machines', '/machines')],
    tailscale: () => [link('See the machine', '/machines/' + a.peer)],
    session: () => [a.order && copy(a.order, 'Copy the command')],
    config: () => [link('See Settings', '/settings')],
    at_once: () => [button('Back to one', does(() => api('/config', 'PATCH', { settings: { at_once: '"repo"' } })))],
  }[a.kind]?.() || [];
  const left = as.length - 1;
  return notice(a, [left > 0 && h('span', { class: 'left' }, `${left} more`), ...what,
    button(stroke('bad', 18), close, 'icon', { 'aria-label': 'Close the notice' })]);
}

function notice(a, does, bad) {
  return h('div', { class: 'strip', key: 'strip' }, h('section', { role: 'status', class: 'notice raised', key: a.id || 'network' },
    h('span', { class: 'says' }, h('span', { class: bad ? 'bad' : '' }, stroke(bad ? 'bad' : 'notice')), h('span', null, h('b', null, a.text), h('span', { class: 'faint' }, a.detail), wentWrong(notices))),
    does.length > 0 && h('span', { class: 'does' }, does)));
}

const withoutToken = () => h('main', { id: 'content', class: 'short' }, headline('Open the panel from trun.', 'That way only whoever uses this machine sees it.'),
  why && h('p', { class: 'faint' }, why),
  h('div', { class: 'line' }, h('code', { tabindex: '0' }, 'trun panel'), copy('trun panel')));

const loading = () => h('main', { id: 'content', key: 'loading', 'aria-busy': 'true' }, lost && headline('trun does not answer.', 'It may be starting.'));

let lost = false;
setTimeout(() => { lost = true; render(); }, 1500);

let pending = false;
function render() {
  if (pending) return;
  pending = true;
  queueMicrotask(() => { pending = false; draw(); });
}
onRepaint(render);

function draw() {
  const root = document.getElementById('root');
  if (!inside) {
    document.title = 'trun';
    section = '';
    paint(root, header(), withoutToken());
    return icon();
  }
  const present = live.snapshot && screen;
  paint(root, header(), strip(), present ? h('main', { id: 'content', class: screen.cls || '', key: location.pathname }, screen.view()) : loading());
  if (present) {
    if (height !== null) scrollTo(0, height);
    height = null;
    document.title = `${screen.title()} · trun`;
    screen.painted?.();
  }
  icon();
}

setInterval(() => document.visibilityState === 'visible' && inside && screen?.beats?.() && render(), 1000);
document.addEventListener('visibilitychange', render);
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', render);

connect();
enter();
