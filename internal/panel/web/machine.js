// A machine: its cores, its CPU, how it is reached, what it can do and how it is (R-13).
import { h, live, api, post, button, headline, section, square, color, machine as find, since, elapsed, upper, stop, list, thousands, decimal, count, attempt, wentWrong, repaint, go, copy, announce, focusOn } from '/base.js';
import { installed } from '/installed.js';
import { cores, notTaking, takenBy, via } from '/now.js';

const ORDINAL = ['first', 'second', 'third', 'fourth', 'fifth', 'sixth', 'seventh', 'eighth'];
const SYSTEM = { macos: 'macOS', linux: 'Linux', windows: 'Windows' };
const named = x => x.replace(/^python(?=\d)/, 'Python ').replace(/^flutter(\d.*)/, 'Flutter $1 in fvm');
const pair = (a, b, stands, key) => h('li', { class: 'pair', key }, h('span', null, a), h('span', { class: stands ? 'stands' : '' }, b));

function chart(m, high) {
  const cs = m.cpu_hour || [], n = Math.max(cs.length, 2), y = c => 60 - Math.max(1, Math.min(99, c)) * 0.6, known = cs.filter(c => c >= 0);
  const parts = [[]]; // the minutes it was asleep (-1) are a gap
  (cs.length > 1 ? cs : [m.cpu, m.cpu]).forEach((c, i) => c < 0 ? parts.push([]) : parts.at(-1).push(`${(300 * (60 - n + 1 + i) / 60).toFixed(1)},${y(c).toFixed(1)}`));
  return h('svg', { class: 'chart', viewBox: '0 0 300 60', preserveAspectRatio: 'none', role: 'img', 'aria-label': known.length ? `CPU of ${m.name} in the last hour, between ${Math.min(...known)} and ${Math.max(...known)} %; now, ${m.cpu} %` : `CPU of ${m.name}: now, ${m.cpu} %` },
    h('line', { x1: 0, y1: y(high), x2: 300, y2: y(high), 'vector-effect': 'non-scaling-stroke' }), parts.filter(t => t.length > 1).map(t => h('polyline', { points: t.join(' '), 'vector-effect': 'non-scaling-stroke' })));
}

// How what a project needs is there (0007, R-25): what is said, and why. In which folder it is fixed
// is not known here; trun recipe says how.
const FIX = what => [what, ' ', h('span', { class: 'mono' }, 'trun recipe'), ', in its folder.'];
function there(r, down) {
  const next = r.again && 'It will be tried with the next job.'; // it no longer holds: there is nothing to press
  if (r.state === 'trying') return { says: down ? 'It was being prepared' : `Being prepared for ${elapsed(Date.now() - new Date(r.when))}` };
  if (r.state === 'unchecked') return { says: 'Ready', why: FIX(`${!r.commit && r.cause ? stop(upper(r.cause)) : 'When it was tried, no test loaded.'} To see what came out:`) };
  if (r.state === 'cancelled') return { says: 'Its preparation was cancelled', why: next };
  if (r.state !== 'broken') return { says: 'Ready' };
  if (r.missing) return { says: upper(r.cause || `it lacks ${r.missing}`), why: next || FIX('To see how to install it:'), no: true, next };
  return { says: 'Does not work', why: next ? `${r.cause ? stop(r.cause) + ' ' : ''}${next}` : FIX(`${r.cause ? stop(r.cause) + ' ' : ''}To see how to fix it:`), no: true, next };
}

export function machine(key) {
  const s = { error: '', sure: false, deletes: false, names: null, n: null, networks: null, ps: null };
  const has = installed(key);
  let open = true, was = '', changes = -1, clock = 0;

  const networks = async () => { try { const x = await api(`/machines/${key}/networks`); if (open) s.networks = x; } catch { s.networks = null; } repaint(); };
  const projects = async () => { try { const x = await api(`/machines/${key}/projects`); if (open) s.ps = x; } catch { if (live.connected) s.ps ||= []; } repaint(); };
  function look() {
    const m = find(key);
    if (!m) return;
    if (m.state !== was && !m.self) { was = m.state; if (m.state !== 'down') networks(); }
    const c = live.snapshot.changes + JSON.stringify([m.marks, m.apart, m.recipes]);
    if (c !== changes) { changes = c; projects(); }
    if (s.n === m.budget) s.n = null;
  }
  look();

  const giveUp = () => { s.names = null; focusOn('rename'); repaint(); };
  const rename = e => {
    e.preventDefault();
    const name = s.names.trim();
    if (!name || name === find(key).name) return giveUp();
    attempt(async () => { await post(`/machines/${key}/rename`, { name }); s.names = null; focusOn('rename'); announce('Name changed'); }, s);
  };
  const unlink = () => attempt(async () => {
    await post(`/machines/${key}/unlink`, { delete: s.deletes });
    go('/machines');
  }, s);

  // What would be cut off: what runs on it for others and what is its own and runs on others.
  const cutsOff = () => live.snapshot.jobs.filter(t => t.peer && t.state !== 'queued' && (t.from === key) !== (t.peer === key)).map(t => `${t.runner} of ${t.repo}`);

  function confirm(m) {
    const xs = cutsOff(), what = m.self ? 'Leave the group' : 'Unlink';
    return h('section', { role: 'alertdialog', 'aria-label': m.self ? what : `${what} ${m.name}`, class: 'box raised', key: 'sure' },
      h('div', null, h('h2', null, m.self ? 'Leave the group?' : `Unlink ${m.name}?`),
        h('p', { class: 'note' }, m.self ? 'This machine stays on its own, with its settings. The others stay together.' : 'Neither it nor your other machines will be able to send each other jobs.'),
        xs.length > 0 && h('p', null, `It has ${count(xs.length, 'job', 'jobs')} running that will be cut off: ${list(xs)}.`)),
      !m.self && h('label', { class: 'tick' }, h('input', { type: 'checkbox', checked: s.deletes, onchange: e => { s.deletes = e.target.checked; } }), 'Also delete the copies of your code it has'),
      h('div', { class: 'actions' }, button(what, unlink, 'danger'), button('No', () => { s.sure = false; focusOn('unlink'); repaint(); }, '', { onCreate: el => queueMicrotask(() => el.focus()) })));
  }

  function canDo() {
    if (!s.ps) return h('p', { class: 'note' }, 'Looking…');
    const can = s.ps.filter(p => !p.loose);
    if (!s.ps.length) return h('p', { class: 'note' }, 'It will appear here when you launch a job.');
    const again = (p, name = p.name) => button('Try again', () => attempt(async () => { await post(`/machines/${key}/retry`, { project: p.project }); announce('It will be tried again'); }, s), 'plain', { 'aria-label': `Try ${name} again` });
    // One line per runner only if they are not all the same. What a mark already says is not repeated.
    const byRunner = (p, mark) => {
      const all = p.recipes.filter(r => !mark || r.state === 'broken' || mark.runner && !r.runners?.includes(mark.runner))
        .map(r => ({ r, x: there(r, find(key)?.state === 'down'), same: JSON.stringify([r.state, r.cause, r.missing, r.again]) })), equal = !mark && all.every(q => q.same === all[0].same);
      return (equal ? all.slice(0, 1) : all).map(({ r, x }) => {
        const of = equal ? all.flatMap(q => q.r.runners || []) : r.runners || [];
        const name = of.length && (!equal || x.no) ? `${p.name}: ${list(of)}` : p.name;
        return h('li', { class: 'pair', key: `${p.project} ${r.recipe} ${r.runner}` }, h('span', null, square(color(p), 'small'), name), h('span', { class: x.no ? 'stands' : '' }, x.says, x.no && !x.next && again(p, name)), x.why && h('span', { class: 'cause' }, x.why));
      });
    };
    const one = p => {
      const q = p.marks?.[0];
      if (!p.missing && !q && p.recipes) return byRunner(p);
      return [oneLine(p, q), !p.missing && q && p.recipes && byRunner(p, q)];
    };
    const oneLine = (p, q) => {
      const what = p.missing ? (SYSTEM[p.missing] ? `It needs ${SYSTEM[p.missing]}` : `It lacks ${named(p.missing)}`) : q ? upper(q.missing ? `It lacks ${named(q.missing)}` : q.reason) + (q.runner ? ` (${q.runner})` : '') : 'Ready';
      return pair([square(color(p), 'small'), p.name], [what, what !== 'Ready' && !SYSTEM[p.missing] && again(p)], what !== 'Ready', p.project);
    };
    const apart = s.ps.flatMap(p => (p.apart || []).map(q => pair([square(color(p), 'small'), `${p.name}: ${q.a === q.b ? `two ${q.a}` : `${q.a} and ${q.b}`}`], [`One at a time until ${since(q.until)} (${q.sign})`, again(p)], true, `${p.project} ${q.a} ${q.b} ${q.toml}`)));
    return [h('ul', { class: 'list' }, can.map(one)), h('p', { class: 'note' }, 'What it cannot do is given to another machine.'),
      apart.length > 0 && [h('h3', { class: 'minor', key: 'apart' }, 'What clashed'), h('ul', { class: 'list', key: 'pairs' }, apart)]];
  }

  return {
    cls: 'wide',
    title: () => find(key)?.name || 'A machine',
    closes() { open = false; },
    changes(ev) {
      if (ev === 'connection') { changes = -1; was = ''; } // what did not arrive is asked for again
      if (ev === 'state') look();
    },
    beats() {
      if (++clock % 20 === 0 && s.networks) networks();
      return find(key)?.state !== 'down' && !!s.ps?.some(p => p.recipes?.some(r => r.state === 'trying'));
    },
    view() {
      const f = live.snapshot, i = f.peers.findIndex(m => m.key === key), m = f.peers[i];
      if (!m) return [headline('That machine is not here.', 'You may have unlinked it.'), h('div', { class: 'foot' }, h('a', { href: '/machines', class: 'button primary' }, 'See your machines'))];
      const down = m.state === 'down', no = notTaking(m), alone = f.peers.length < 2, high = JSON.parse(f.settings.cpu || '[85,70]')[0];
      const order = f.mode === 'order' && !alone ? `The ${ORDINAL[i] || `number ${i + 1}`} on your list.` : '';
      const below = down ? `Offline since ${m.since ? since(m.since) : 'a while ago'}.` : m.self ? (order ? `This machine. ${order}` : 'This machine.') : order || `${via(m)}.`;
      const total = m.logical_cores, n = s.n ?? m.budget;
      const times = s.networks || {}, ways = [['local Wi-Fi', 'Local Wi-Fi'], ['Tailscale', 'Tailscale']];
      return [
        headline(m.name, below, button('Rename', () => { s.names = m.name; repaint(); }, '', { key: 'names', id: 'rename' }), !alone && button(m.self ? 'Leave the group' : 'Unlink', () => { s.sure = true; repaint(); }, 'red', { key: 'unlink', id: 'unlink' })),
        wentWrong(s),
        s.names !== null && h('form', { class: 'rename', key: 'name', onsubmit: rename }, h('label', null, h('span', { class: 'strong' }, 'Name'), h('input', { type: 'text', class: 'text-line', maxlength: '40', autocomplete: 'off', spellcheck: 'false', value: s.names, oninput: e => { s.names = e.target.value; }, onkeydown: e => { if (e.key === 'Escape') giveUp(); }, onCreate: el => queueMicrotask(() => { el.focus(); el.select(); }) })),
          h('button', { type: 'submit', class: 'button primary' }, 'Save'), button('Cancel', giveUp)),
        s.sure && confirm(m),
        has.asks(m),
        down && h('p', { class: 'note', key: 'down' }, 'This is the last that is known about it. It connects by itself as soon as it answers.'),
        no && !down && h('p', { class: 'note', key: 'no' }, `It takes no jobs now: ${{ 'Not used': '"Use" is switched off', 'Another version': 'it has another version of trun', 'Low on disk': 'it is low on disk' }[no] || `its ${no}`}.`),
        h('section', { 'aria-label': 'Cores', class: 'budget', key: 'cores' }, cores(s.n === null || down ? m : { ...m, budget: n }, 'thick'),
          !down && takenBy(m) && h('p', { class: 'note' }, takenBy(m)),
          !down && h('div', { class: 'control' }, h('label', { for: 'cores' }, h('span', { class: 'strong' }, 'Cores for trun'), h('br'), h('span', { class: 'faint' }, 'The others are always left free for you.')),
            h('span', { class: 'slider' }, h('input', { id: 'cores', type: 'range', min: 1, max: total, value: n, 'aria-valuetext': `${n} of ${total}`, oninput: e => { s.n = Number(e.target.value); repaint(); },
              onchange: e => { const v = Number(e.target.value); attempt(async () => { try { await post(`/machines/${key}/cores`, { cores: v }); } catch (x) { s.n = null; throw x; } }, s); } }), h('output', { for: 'cores' }, `${n} of ${total}`)))),
        h('div', { class: 'columns', key: 'one' },
          section('cpu', 'CPU, last hour', down ? h('p', { class: 'note' }, 'It is not known until it comes back.') : [chart(m, high), h('p', { class: 'note' }, `Now at ${m.cpu} %. The dotted line is ${high} %, where it stops taking jobs.`)]),
          !m.self && section('network', 'How it is reached', down ? h('p', { class: 'note' }, 'It cannot be reached at all now.') : [h('ul', { class: 'list' }, ways.map(([k, t]) => {
            const used = m.network === k, ms = times[k] ?? (used ? m.latency_ms : null);
            return pair(t, used ? `${ms ? `${Math.round(ms)} ms, ` : ''}in use` : ms ? `${Math.round(ms)} ms, in reserve` : s.networks ? 'Not reachable' : 'Looking…', used, k);
          })), h('p', { class: 'note' }, m.notice ? stop(upper(m.notice)) : 'If they share a Wi-Fi, always over it.')]),
          m.self && section('claude', 'Claude Code', h('p', { class: 'note' }, !m.claude.folders ? 'It is not on this machine.' : m.claude.with === m.claude.folders ? 'With the notice in place: its agents know how to ask for a turn.' : ['Without the notice. It is put in ', h('a', { href: '/settings' }, 'Settings'), '.']))),
        h('div', { class: 'columns', key: 'two' },
          section('projects', 'What it can do', canDo()),
          has.part(m),
          section('state', 'State', [h('ul', { class: 'list' },
            pair(`trun ${m.version.split('+')[0]}`, m.state === 'other_version' ? m.updating ? 'Updating…' : ['Another version', button('Update it', () => attempt(() => post(`/machines/${key}/update`), s), 'plain')] : down ? '' : 'Up to date', m.state === 'other_version', 'v'),
            m.updating && h('li', { class: 'pair', key: 'updating' }, h('span', { class: 'faint' }, 'It is applied when what is running finishes.')),
            pair('On power-up', m.startup === 'auto' ? 'It starts by itself' : 'It has to be opened', m.startup !== 'auto', 'a'),
            m.no_session && pair('When the session closes', ['It stops', copy(m.no_session, 'Copy the command')], true, 's'),
            m.ram_gb && pair('RAM', `${decimal(m.ram_used_gb || 0)} of ${Math.round(m.ram_gb)} GB`, false, 'r'),
            m.disk_gb && pair('Disk', `${thousands(Math.round(m.disk_gb))} GB free`, no === 'Low on disk', 'd')),
          h('details', null, h('summary', null, 'Technical details'), h('p', { class: 'note' }, `${SYSTEM[m.system] || m.system}, ${total} threads. ${(m.capabilities || []).filter(c => !SYSTEM[c]).join(', ')}.`))])),
      ];
    },
  };
}
