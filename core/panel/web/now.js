// Now: what is running, where, what is waiting and what is left free (R-4 to R-7).
import { h, live, button, link, headline, section, square, stroke, color, who, whatItDoes, pathOf, elapsed, count, since, upper, machine, nameOf, post, attempt, wentWrong, repaint, copy, list, cancel, cancelling, focusOn } from '/base.js';
import { waits as whyItWaits, withCores } from '/job.js';

// notTaking says why a machine cannot take a job now; empty if it can.
export function notTaking(m) {
  if (m.state === 'down') return 'Offline';
  if (m.state === 'other_version') return 'Another version';
  if (!m.use) return 'Not used';
  if (m.not_taking) return /disk/.test(m.not_taking) ? 'Low on disk' : upper(m.not_taking);
  if (m.held_back) return `CPU at ${m.cpu} %`;
  return '';
}
// What a job takes from the budget has tenths (0009): added up, they are rounded again.
const tenths = n => Math.round(n * 10) / 10;
const taken = c => c.cores_taken || c.cores;
const inUse = m => (m.running_jobs || []).reduce((n, c) => n + taken(c), 0);
// takenBy says what is taken of a machine, and by which projects (0009, R-8).
export const takenBy = m => {
  const by = new Map();
  for (const c of m.running_jobs || []) by.set(c.repo, (by.get(c.repo) || 0) + taken(c));
  return by.size ? `${tenths(inUse(m))} of ${m.budget} cores: ${list([...by].map(([repo, n]) => `${tenths(n)} with ${repo}`))}.` : '';
};
export const freeOn = m => notTaking(m) ? 0 : tenths(Math.max(0, m.budget - inUse(m)));

export function via(m, withMS) {
  if (m.self) return 'This machine';
  if (m.state === 'down') return m.since ? `Offline since ${since(m.since)}` : 'Offline';
  const r = m.network ? upper(m.network) : 'Connecting';
  return withMS && m.latency_ms ? `${r}, ${Math.round(m.latency_ms)} ms` : r;
}

// A little bar for each core: in the colour of the project that takes it, or of each one if they
// share it; grey if it is free, a dot if it is for you and a dash if it cannot be used now.
export function cores(m, cls = '') {
  const down = m.state === 'down', says = [], is = [];
  const add = (n, c, style) => { for (let i = 0; i < n; i++) is.push(h('i', { class: c, style })); };
  const total = Math.max(m.logical_cores, m.budget);
  let at = 0; // how far they are taken
  const parts = [], no = notTaking(m); // of each bar: a colour, and how much of it
  if (down) add(total, 'dash');
  if (!down) for (const c of m.running_jobs || []) {
    const from = at;
    at = tenths(Math.min(at + taken(c), total));
    for (let i = Math.floor(from); i < at; i++) (parts[i] ||= []).push([color(c), tenths(Math.min(at, i + 1) - Math.max(from, i))]);
    says.push(`${tenths(at - from)} with ${c.repo}`);
  }
  parts.forEach((p, i) => add(1, '', { '--c': fill(p, !no && i < m.budget) }));
  const left = total - parts.length;
  const l = no ? 0 : Math.min(Math.max(0, m.budget - parts.length), left), yours = Math.min(Math.max(0, total - m.budget), left - l), unused = left - l - yours;
  if (!down) {
    add(l, '');
    add(unused, 'dash');
    add(yours, 'yours');
  }
  for (const [n, what] of [[freeOn(m), 'free'], [no ? m.budget - at : 0, 'that cannot be used now'], [total - Math.max(at, m.budget), 'for you']]) if (tenths(n) > 0) says.push(`${tenths(n)} ${what}`);
  return h('div', { role: 'img', 'aria-label': down ? 'Offline' : `${total} cores: ${list(says)}`, class: `cores ${cls}`, style: { '--n': total } }, is);
}

// fill is the background of a bar, from below, with a line where each job ends: two of the same
// project have the same colour. What is left of it is grey only if a job can take it.
function fill(parts, free) {
  if (parts.length === 1 && parts[0][1] === 1) return parts[0][0];
  let at = 0;
  const stops = parts.map(([c, n]) => {
    const from = at * 100, to = (at = tenths(at + n)) * 100;
    return to < 100 ? `${c} ${from}% calc(${to}% - 1px), var(--background) calc(${to}% - 1px) calc(${to}% + 1px)` : `${c} ${from}% ${to}%`;
  });
  return `linear-gradient(to top, ${stops.join(', ')}, ${free ? 'var(--cell)' : 'transparent'} calc(${at * 100}% + 1px))`;
}

export function device(m, below) {
  const down = m.state === 'down', no = !m.self && down ? '' : notTaking(m), n = down ? 0 : tenths(inUse(m));
  return h('li', { key: m.key }, cores(m), h('div', null, h('a', { href: `/machines/${m.key}`, class: 'name' + (m.state === 'down' && !m.self ? ' faint' : '') }, m.name), h('div', { class: 'below' }, below || via(m) + (n ? `. ${n} of ${m.budget} cores` : '') + (no ? `. ${no}` : ''))));
}

export function launch() {
  const command = 'trun npm test';
  return h('section', { 'aria-label': 'How to launch one', class: 'section', key: 'launch' },
    h('p', { class: 'note' }, 'Put trun in front of what you always launch, in the folder of your project:'),
    h('div', { class: 'line' }, h('code', { tabindex: '0' }, command), copy(command)));
}

export function where(t) {
  const n = nameOf(t.peer);
  if (t.state === 'copying') return `Copying the code to ${n}`;
  if (t.state === 'installing') return `Installing dependencies on ${n}`;
  return t.cores ? `${n}, with ${withCores(t.cores, t.cores_taken)}${t.helper ? `, and ${nameOf(t.helper)}, with ${t.helper_cores}` : ''}` : n;
}

const STEPS = [['Sign in with the same Tailscale account', 'On all of them. That way trun knows they are yours and finds them by itself.'], ['Install trun on the others', 'One line in their terminal.'], ['Choose which ones are linked', 'From any of them. The others find out.']];

export function now() {
  const s = { asks: '', error: '' };

  // What is being prepared is not a job: it is told apart, and it can be cancelled too (0007, R-10).
  // Several machines can try the same thing at once, for the same job: they are cancelled together.
  const prepared = f => {
    const all = new Map();
    for (const m of f.peers) for (const c of m.state === 'down' ? [] : m.running_jobs || []) {
      if (!c.trial) continue;
      const k = `${c.origin}/${c.id}`, x = all.get(k);
      if (x) x.trial.push(m.name); else all.set(k, { ...c, from: c.origin, trial: [m.name] });
    }
    return [...all.values()];
  };

  function row(t, waiting) {
    const k = `${t.from}/${t.id}`, asks = s.asks === k, id = 'remove-' + k;
    const t0 = !waiting && t.started_at ? t.started_at : t.queued_at;
    return h('li', { class: 'row', key: k },
      h('span', { class: 'what', title: t.command_line }, square(color(t), waiting || t.trial ? 'hollow' : ''), h('span', null, t.trial ? h('span', { class: 'strong' }, who(t)) : h('a', { href: pathOf(t) }, who(t)), ' ', h('span', { class: 'faint' }, whatItDoes(t)))),
      h('span', { class: 'where' }, t.trial ? `Preparing its environment on ${list(t.trial)}` : waiting ? whyItWaits(t.reason, t.from) : where(t)),
      h('span', { class: 'time' }, elapsed(Date.now() - new Date(t0))),
      h('span', { class: 'remove' }, cancelling(t.from, t.id) ? h('span', { class: 'faint' }, 'Cancelling…') : asks
        ? [button('Cancel', () => { s.asks = ''; cancel(t.from, t.id, s); }, 'danger', { key: 'yes', 'aria-label': `Cancel ${who(t)}, yes`, onCreate: el => queueMicrotask(() => el.focus()) }), button('No', () => { s.asks = ''; focusOn(id); repaint(); }, '', { key: 'no' })]
        : button(stroke('bad', 18), () => { s.asks = k; repaint(); }, 'icon', { key: 'asks', id, 'aria-label': `Cancel ${who(t)} ${whatItDoes(t)}` })));
  }

  const isAlone = () => live.snapshot.peers.length < 2 && !live.snapshot.jobs.length && !live.snapshot.paused;
  return {
    get cls() { return isAlone() ? 'short' : ''; },
    title: () => {
      const n = live.snapshot.jobs.filter(t => t.state !== 'queued').length;
      return n ? `(${n}) Now` : 'Now';
    },
    beats: () => live.snapshot?.jobs.length > 0 || live.snapshot && prepared(live.snapshot).length > 0,
    view() {
      const f = live.snapshot, running = f.jobs.filter(t => t.state !== 'queued'), waiting = f.jobs.filter(t => t.state === 'queued');
      const free = tenths(f.peers.reduce((n, m) => n + freeOn(m), 0)), onlyOne = f.peers.length < 2, prep = prepared(f), nothing = !f.jobs.length && !prep.length;
      const pause = button(f.paused ? 'Resume' : 'Pause', () => attempt(() => post(`/queue/${f.paused ? 'resume' : 'pause'}`), s), f.paused ? 'primary' : '', { key: 'pause' });
      if (isAlone()) return first(s);
      const some = `${count(running.length, 'job', 'jobs')} running.`, queued = `${count(waiting.length, 'job', 'jobs')} waiting.`;
      let above, below;
      if (f.paused) [above, below] = running.length ? [some, 'The queue is paused.' + (waiting.length ? ' ' + queued : '')] : ['The queue is paused.', waiting.length ? queued : 'No job gets in.'];
      else if (nothing) [above, below] = ['All free.', free ? `${count(free, 'core', 'cores')} waiting for work.` : 'Right now no machine takes jobs.'];
      else [above, below] = [running.length ? some : 'Nothing running.', free ? `${count(free, 'core', 'cores')} free.` : 'No core is free.'];
      return [headline(above, below, pause), wentWrong(s),
        h('ol', { 'aria-label': f.mode === 'order' ? 'Your machines, in your order' : 'Your machines', class: 'machines', key: 'machines' }, f.peers.map(m => device(m))),
        running.length > 0 && section('running', 'Running', h('ul', { class: 'list' }, running.map(t => row(t, false)))),
        waiting.length > 0 && section('queued', 'Queued', h('ul', { class: 'list' }, waiting.map(t => row(t, true)))),
        prep.length > 0 && section('prepared', 'Being prepared', [h('ul', { class: 'list' }, prep.map(t => row(t, false))),
          h('p', { class: 'note' }, 'The first time, or when its dependencies change. Meanwhile, its jobs go to the machines that are ready.')]),
        nothing && launch(),
        onlyOne && h('div', { class: 'foot', key: 'invites' }, link('Link machines', '/link'), h('span', { class: 'faint' }, 'With another machine, trun shares the work between the two.'))];
    },
  };
}

function first(s) {
  const self = machine(live.snapshot.self);
  return [headline('Link your machines.', 'Whatever system they have.'), wentWrong(s),
    h('ol', { class: 'list steps', key: 'steps' }, STEPS.map(([a, b], i) => h('li', null, h('span', null, i + 1), h('span', null, h('span', { class: 'strong' }, a), h('span', { class: 'faint' }, b))))),
    h('div', { class: 'foot', key: 'foot' }, link('Choose machines', '/link', 'primary'), link('Install trun on another machine', '/link?install', 'plain')),
    section('meanwhile', 'Meanwhile, on this one', [h('ol', { 'aria-label': 'This machine', class: 'machines' }, self && device(self, freeOn(self) ? `All free. ${count(freeOn(self), 'core', 'cores')} waiting for work` : notTaking(self))), launch()])];
}
