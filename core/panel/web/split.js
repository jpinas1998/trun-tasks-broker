// How the split is going: the targets, why the jobs wait and where they went (0005, R-11).
import { h, live, api, button, headline, section, square, color, who, whatItDoes, pathOf, lasts, thousands, date, when, count, list, upper, stop, repaint, wentWrong } from '/base.js';
import { ending } from '/job.js';

const DAYS = 7, PAGE = 20, MOST = 500; // what the server gives at once

const CAUSES = { // how it is named, and how it goes on after "because"
  resource: ['Another job uses the same', 'another job uses the same'],
  folder: ['Another job uses its folder', 'another job uses their folder'],
  cores: ['Not enough free cores', 'there were not enough free cores'],
  cpu: ['The CPU is busy', 'the CPU was busy'],
  memory: ['Little memory is left', 'little memory was left'],
  pause: ['The pause between two jobs', 'of the pause between two jobs'],
  turn: ['Another one goes ahead', 'another one went ahead'],
  reply: ['Another machine had not answered', 'another machine had not answered'],
  machine: ['No machine that can run it takes jobs', 'no machine that could run them took jobs'],
  stopped: ['The queue was stopped', 'the queue was stopped'],
};
const REPEATS = { worse_there: 'it comes out worse there', not_loaded: 'it does not load there', missing: 'something is missing there' };

// roomText makes a sentence of the reason why free cores were no good.
export const roomText = r => r.startsWith('missing ') ? 'Something is missing there: ' + r.slice(8) : /^(uses|can|cannot|waits) /.test(r) ? 'It ' + r : upper(r);
const lower = s => s && s[0].toLowerCase() + s.slice(1);
const pct = x => `${(Math.floor(x * 10 + 1e-6) / 10).toFixed(1).replace(/\.0$/, '')} %`; // down: rounded up, 94.96 would read as the 95 it does not reach
const day = d => date(d + 'T12:00');

function targets(gs, stopped) {
  const says = {
    wait: g => `of the jobs wait less than a minute. The target is ${pct(g.limit)}.${stopped ? ' The time the queue was stopped does not count.' : ''}`,
    room: g => `of the wait is with free cores somewhere. The target is less than ${pct(g.limit)}, or less than 10 minutes in all.`,
    away: g => `of the ones sent have to run elsewhere because of the machine. The target is less than ${pct(g.limit)}.`,
  };
  const why = w => w.cause ? lower((CAUSES[w.cause] || [w.cause])[0]) : REPEATS[w.reason] || lower(roomText(w.reason));
  return h('ul', { class: 'targets' }, gs.map(g => h('li', { key: g.id },
    h('b', null, g.state === 'too_few' ? '–' : pct(g.pct), ' ', h('small', null, { met: 'Met', missed: 'Not met' }[g.state] || 'Not enough jobs yet')),
    h('span', null, says[g.id]?.(g)),
    g.state === 'missed' && g.worst && h('span', { class: 'why' }, stop(`Above all, ${why(g.worst)}`)))));
}

// bars are what made them wait, from most to least; each one leads to its jobs.
function bars(cs, name, to, under) {
  const most = Math.max(...cs.map(c => c.s));
  return h('ul', { class: 'list waits' }, cs.map(c => h('li', { key: name(c) },
    h('a', { href: '/history/waits?' + new URLSearchParams(to(c)) }, name(c)), h('span', null, lasts(c.s * 1000)),
    h('div', { class: 'length', 'aria-hidden': 'true', style: { width: c.s / most * 100 + '%' } }), h('span', { class: 'under' }, under(c)))));
}

const minor = (id, title, body, cls = '') => h('section', { 'aria-labelledby': id, class: `section ${cls}`, key: id }, h('h2', { id, class: 'minor' }, title), body);
const facts = ps => h('div', { class: 'facts' }, ps.map(([a, b]) => h('div', { class: 'pair', key: a }, h('span', null, a), h('span', null, b))));

// how the figures are to be read: since when, what is missing and whether they are compared.
function reading(s) {
  const n = s.now, late = s.machines.filter(m => m.missing_days?.length), jobs = count(n.jobs, 'job', 'jobs').replace(/^\d+/, thousands(n.jobs));
  const since = Date.now() - new Date(s.measured_since) < s.days * 864e5 ? `Measured since ${date(s.measured_since)}` : `Last ${s.days} days`;
  const p = n.jobs ? ` Half of them start ${n.wait_p50_s < 1 ? 'at once' : `in ${lasts(n.wait_p50_s * 1000)}`}, 95 % within ${lasts(n.wait_p95_s * 1000)}, and the one that waited the most took ${lasts(n.wait_max_s * 1000)}.` : '';
  const compared = late.length ? ` The data of ${list(late.map(m => `${m.name} for ${list(m.missing_days.map(day))}`))} has not arrived: neither its cores nor the totals are compared with the days before.`
    : s.before ? '' : ' It is not compared yet with the days before.';
  return `${since}, ${jobs}.${p}${compared}`;
}

// counted says since when the reserved cores are counted by what is expected, and where (0009, R-9).
function counted(ms) {
  const on = ms.filter(m => m.reserved_since), days = new Set(on.map(m => m.reserved_since));
  if (!on.length) return '';
  const since = days.size === 1 && on.length === ms.filter(m => !m.not_measured).length ? `Since ${day(on[0].reserved_since)}` : upper(list(on.map(m => `on ${m.name} since ${day(m.reserved_since)}`)));
  return `${since}, a job reserves what it is expected to use; before, all it was granted. The two are not compared.`;
}

// split is the block of History.
export function split(s, blamed) {
  if (!s) return null;
  if (!s.measured_since || s.measured_since.startsWith('0001')) return section('split', 'How the split is going', h('p', { class: 'note' }, 'Nothing has been measured yet. It starts with the next job.'));
  const n = s.now, causes = n.causes || [], room = n.with_room || [];
  const compared = s.before || s.machines.some(m => m.missing_days?.length); // if one is late, the others are compared all the same
  const guilty = c => {
    const t = blamed[`${c.from}/${c.id}`];
    return t && [' Above all, because of ', square(color(t), 'small'), h('a', { href: pathOf(t) }, `${t.repo} ${whatItDoes(t)}`)];
  };
  return h('div', { class: 'stack split', key: 'split' },
    section('split', 'How the split is going', [h('p', { class: 'note' }, reading(s)), targets(s.goals, causes.some(c => c.cause === 'stopped'))]),
    h('div', { class: 'columns' },
      minor('why', 'Why they wait', causes.length ? bars(causes, c => (CAUSES[c.cause] || [upper(c.cause)])[0], c => ({ cause: c.cause }), c => [h('span', null, stop(count(c.jobs, 'job', 'jobs'))), guilty(c)]) : h('p', { class: 'note' }, 'None has waited.'), 'large'),
      h('div', { class: 'small stack' },
        minor('used', 'Reserved cores', [facts(s.machines.map(m => [m.name, m.not_measured ? 'not measured' : pct(Math.round(m.used_pct)) + (m.before_pct !== undefined && compared ? `, before ${pct(Math.round(m.before_pct))}` : '')])), counted(s.machines) && h('p', { class: 'note' }, counted(s.machines))]),
        minor('went', 'Where they went', facts([['To another machine', n.away], ['Launched again', n.repeated], ['With --local', n.local], ['Left without starting', n.left]].map(([a, b]) => [a, thousands(b)]))))),
    room.length > 0 && minor('room', 'They waited with free cores somewhere', bars(room, c => roomText(c.reason), c => ({ room: c.reason }), c => count(c.jobs, 'job', 'jobs'))));
}

// waits is the screen of the jobs that waited because of something.
export function waits() {
  const q = new URLSearchParams(location.search), cause = q.get('cause') || '', room = q.get('room') || '';
  const s = { x: null, n: PAGE, error: '' };
  let open = true, was = '';
  const ask = async () => {
    try {
      const x = await api('/waits?' + new URLSearchParams({ ...(cause ? { cause } : { room }), days: DAYS, n: s.n }));
      if (open) s.x = x;
      s.error = '';
    } catch (e) { s.error = e.message; }
    repaint();
  };
  const look = () => {
    const f = live.snapshot, is = f && `${f.changes} ${f.jobs.map(t => `${t.from}/${t.id}${t.state === 'queued'}`)}`; // also when one starts
    if (!f || is === was) return;
    was = is;
    ask();
  };
  look();
  const title = cause ? `They waited because ${(CAUSES[cause] || [0, `of: ${lower(cause)}`])[1]}.` : 'They waited with free cores somewhere.';
  const row = t => h('li', { class: 'row', key: `${t.from}/${t.id}` },
    h('span', { class: 'what', title: t.cmd_original || null }, square(color(t)), h('span', null, h('a', { href: pathOf(t) }, who(t)), ' ', h('span', { class: 'faint' }, whatItDoes(t)))),
    h('span', { class: 'where' }, `waited ${lasts(t.waited_ms)}`),
    h('span', { class: 'result' + (t.bad ? ' bad' : '') }, t.t_end ? (t.t_start ? ending(t) : 'Left without starting') : 'In the queue'),
    h('span', { class: 'hour' }, when(t.t_end || t.t_queued)));
  return {
    title: () => 'Why they waited',
    closes() { open = false; },
    changes(ev) {
      if (ev === 'connection') was = ''; // what did not arrive is asked for again
      if (ev === 'state') look();
    },
    view() {
      const x = s.x;
      const total = x && (x.total ? `${count(x.total, 'job', 'jobs').replace(/^\d+/, thousands(x.total))}, ${lasts(x.s * 1000)} in ${DAYS} days.` : `None in the last ${DAYS} days.`);
      return [
        headline(title, total),
        !cause && room && h('p', { class: 'note' }, stop(roomText(room))),
        wentWrong(s),
        x && x.jobs.length > 0 && h('section', { class: 'section', key: 'jobs', 'aria-label': 'Jobs' }, h('ul', { class: 'list' }, x.jobs.map(row)),
          x.total > x.jobs.length && x.jobs.length < MOST && h('div', null, button('See more', () => { s.n += PAGE; return ask(); }))),
        x && !x.total && h('div', { class: 'foot' }, h('a', { href: '/history', class: 'button' }, 'Go to History')),
      ];
    },
  };
}
