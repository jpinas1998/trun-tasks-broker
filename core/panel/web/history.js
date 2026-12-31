// History: how today is going, the timeline, the finished ones and what spends the most (R-10).
import { h, live, api, button, headline, section, selector, square, stroke, color, who, whatItDoes, pathOf, lasts, decimal, hour, when, since, nameOf, count, repaint, wentWrong, elapsed } from '/base.js';
import { ending, bothOf } from '/job.js';
import { launch } from '/now.js';
import { split } from '/split.js';

const PERIODS = { h1: [60, 'Last hour', '1 h'], h6: [360, 'Last 6 hours', '6 h'], h24: [1440, 'Last 24 hours', '24 h'] };
const LAYER = 23, HIGH = 18, MIN = 42; // each bar is 18 px high, plus a 5 px gap
const PAGE = 20;

const COLUMNS = [ // name, value to sort by, text
  ['Project', f => f.repo.toLowerCase(), null], ['Runs', f => f.runs, f => f.runs], ['Mean', f => f.mean_s, f => lasts(f.mean_s * 1000)],
  ['Longest', f => f.max_s, f => lasts(f.max_s * 1000)], ['Fail', f => f.failures_pct, f => `${Math.round(f.failures_pct)} %`], ['Reserved cores', f => f.cpu_hours, f => `${decimal(f.cpu_hours)} h`],
];

// share puts the bars that overlap in different rows.
export function share(bs, from, until) {
  const T = until - from, rows = [];
  const r = bs.map(b => {
    const i = Math.max(0, (b.started_at - from) / T), f = Math.min(1, ((b.ended_at || until) - from) / T);
    return { ...b, left: i * 100, width: Math.max(0.35, (f - i) * 100) };
  }).sort((a, b) => a.left - b.left);
  for (const b of r) {
    let n = rows.findIndex(end => end <= b.left);
    if (n < 0) n = rows.length;
    rows[n] = b.left + b.width + 0.15;
    b.row = n;
  }
  return { bars: r, rows: rows.length };
}

function describe(b, until) {
  const what = `${whatItDoes(b)} in ${who(b)}`, t = b.ended_at ? lasts(b.ended_at - b.started_at) : elapsed(until - b.started_at);
  if (b.helps) return `${what}, helping ${b.helps}, ${t}`;
  if (b.state === 'cut_off' && b.ended_at) return `${what}, cut off at ${hour(b.ended_at)}${b.after ? ` and went on on ${b.after}` : ''}`;
  if (!b.ended_at) return `${what}, running, ${t}`;
  return `${what}, ${t}, ${{ ok: 'fine', cancelled: 'cancelled', timeout: 'ran out of time' }[b.state] || (b.bad ? 'with failures' : 'fine')}`;
}

let left = null; // as it was on leaving: "Back" gives it back the same

export function history() {
  const q = new URLSearchParams(location.search);
  const s = { range: PERIODS[q.get('period')] ? q.get('period') : 'h1', shows: q.get('show') === 'failed' ? 'failed' : 'all', order: 5, down: true, error: '', line: null, accounts: null, ts: null, more: false, focus: {} };
  let open = true, changes = -1, running = '', clock = 0, address = location.search;
  if (live.back && left?.address === address) Object.assign(s, left.s);

  const ask = async (f, path) => {
    try {
      const x = await api(path);
      if (open) f(x);
      s.error = '';
    } catch (e) { s.error = e.message; }
    repaint();
  };
  const line = () => { const r = s.range; return ask(x => { if (r === s.range) s.line = x; }, `/timeline?minutes=${PERIODS[r][0]}`); };
  const accounts = () => ask(x => s.accounts = x, '/stats?days=7');
  const k = t => `${t.from}/${t.id}`;
  const state = () => s.shows === 'failed' ? 'failed' : 'finished';
  const finished = () => {
    const v = s.shows;
    return ask(x => {
      if (v !== s.shows) return;
      if (s.reads) { s.ts = null; s.reads = false; } // the list has been changed
      const present = new Set(x.jobs.map(k)), joins = s.ts?.some(t => present.has(k(t)));
      s.more = joins ? s.more || x.more && s.ts.length <= PAGE : x.more; // what had already been asked for on top stays
      s.ts = joins ? [...x.jobs, ...s.ts.filter(t => !present.has(k(t)))] : x.jobs;
    }, `/jobs?state=${state()}&n=${PAGE}`);
  };
  const more = () => ask(x => {
    const present = new Set(s.ts.map(k));
    s.ts = [...s.ts, ...x.jobs.filter(t => !present.has(k(t)))];
    s.more = x.more;
  }, `/jobs?state=${state()}&n=${PAGE + 5}&before=${new Date(s.ts.at(-1).t_end).getTime() + 1}`);

  function look() {
    const f = live.snapshot;
    if (!f) return;
    if (f.changes !== changes) {
      changes = f.changes;
      accounts();
      finished();
      line();
      return;
    }
    const c = f.jobs.map(t => `${k(t)}${t.state}${t.peer}${t.helper}`).join();
    if (c !== running) line();
    running = c;
  }
  look();

  const putAddress = () => { window.history.replaceState(null, '', location.pathname + (s.range !== 'h1' || s.shows !== 'all' ? '?' + new URLSearchParams({ ...(s.range !== 'h1' && { period: s.range }), ...(s.shows !== 'all' && { show: 'failed' }) }) : '')); address = location.search; };

  // A single tab stop for each machine; between its bars, with the arrows.
  function arrows(e, m, bs) {
    const d = { ArrowLeft: -1, ArrowRight: 1, Home: -1e9, End: 1e9 }[e.key];
    if (!d) return;
    e.preventDefault();
    const i = Math.min(bs.length - 1, Math.max(0, bs.findIndex(b => k(b) + b.started_at === s.focus[m]) + d));
    s.focus[m] = k(bs[i]) + bs[i].started_at;
    repaint();
    const el = e.currentTarget;
    queueMicrotask(() => el.querySelector('[tabindex="0"]')?.focus());
  }

  function lane(key, name, bs, from, until) {
    const { bars, rows } = share(bs, from, until), high = Math.max(MIN, rows * LAYER - (LAYER - HIGH));
    const lift = rows === 1 ? (MIN - HIGH) / 2 : 0;
    if (!bars.some(b => k(b) + b.started_at === s.focus[key])) s.focus[key] = bars.length ? k(bars.at(-1)) + bars.at(-1).started_at : '';
    return h('div', { class: 'lane', key }, h('span', { id: 'c-' + key }, name),
      h('div', { role: 'group', 'aria-labelledby': 'c-' + key, style: { height: high + 'px' }, onkeydown: e => arrows(e, key, bars) },
        bars.map(b => {
          const t = describe(b, until), id = k(b) + b.started_at;
          return h('a', { key: id, href: pathOf(b), title: t, 'aria-label': t, tabindex: id === s.focus[key] ? '0' : '-1', onfocus: () => { if (s.focus[key] !== id) { s.focus[key] = id; repaint(); } },
            class: 'bar' + (b.helps ? ' helps' : '') + (b.bad && b.state !== 'cut_off' ? ' bad' : '') + (b.state === 'cut_off' && !b.helps ? ' cut' : ''),
            style: { left: `min(${Math.min(b.left, 100 - b.width)}%, calc(100% - 4px))`, width: b.width + '%', top: lift + b.row * LAYER + 'px', '--c': color(b) } }, b.bad && b.state !== 'cut_off' && b.width > 1.2 && stroke('bad', 11));
        })));
  }

  function timeline() {
    const x = s.line;
    if (!x) return h('p', { class: 'note' }, 'Reading the history…');
    const until = Math.max(Date.now(), x.until), min = PERIODS[s.range][0] * 60000, from = until - min;
    const ps = new Map();
    for (const bs of Object.values(x.peers)) for (const b of bs) if ((b.ended_at || until) >= from) ps.set(b.loose ? '' : b.project, b);
    const down = live.snapshot.peers.filter(m => m.state === 'down' && m.since);
    return [h('div', { class: 'scrolls', tabindex: '-1', onCreate: el => queueMicrotask(() => { el.scrollLeft = el.scrollWidth; }) }, // on narrow screens, the latest first
      live.snapshot.peers.map(m => lane(m.key, m.name, (x.peers[m.key] || []).filter(b => (b.ended_at || until) >= from), from, until)),
      h('div', { class: 'hours', 'aria-hidden': 'true' }, [0, 1, 2, 3].map(i => h('span', null, hour(from + min * i / 4))), h('span', null, 'now'))),
    ps.size > 0 && h('div', { class: 'legend' }, [...ps].sort((a, b) => a[0] === '' ? 1 : b[0] === '' ? -1 : a[1].repo.localeCompare(b[1].repo)).map(([p, b]) => h('span', { key: p || '-' }, square(color(b), 'small'), p ? b.repo : 'no project')),
      h('span', { key: 'bad' }, square('', 'failure'), 'with failures'),
      Object.values(x.peers).flat().some(b => b.helps && (b.ended_at || until) >= from) && h('span', { key: 'helps' }, square('', 'helps'), 'helping another machine')),
    down.length > 0 && h('div', { class: 'notes' }, down.map(m => h('p', { class: 'note', key: m.key }, `What was launched from ${m.name} since ${since(m.since)} is missing.`)))];
  }

  const row = t => h('li', { class: 'row', key: k(t) },
    h('span', { class: 'what', title: t.cmd_original }, square(color(t)), h('span', null, h('a', { href: pathOf(t) }, who(t)), ' ', h('span', { class: 'faint' }, whatItDoes(t)))),
    h('span', { class: 'where' }, `${bothOf(t, nameOf(t.machine_key || t.from, t.machine))}${t.relaunched_from ? ', relaunched' : ''}${t.repeated_from ? ', repeated' : ''}`),
    h('span', { class: 'result' + (t.bad ? ' bad' : '') }, ending(t)), h('span', { class: 'hour' }, when(t.t_end)));

  function table(fs) {
    const [, value] = COLUMNS[s.order];
    const o = [...fs].sort((a, b) => (value(a) < value(b) ? -1 : value(a) > value(b) ? 1 : 0) * (s.down ? -1 : 1));
    return h('div', { class: 'scrolls' }, h('table', null, h('thead', null, h('tr', null, COLUMNS.map(([t], i) => h('th', { scope: 'col', 'aria-sort': i === s.order ? (s.down ? 'descending' : 'ascending') : null },
      h('button', { type: 'button', onclick: () => { s.down = i === s.order ? !s.down : i > 0; s.order = i; repaint(); } }, t))))),
    h('tbody', null, o.slice(0, 12).map(f => h('tr', { key: (f.project || f.repo) + f.runner }, COLUMNS.map(([, , text], i) => h('td', null, i ? text(f) : h('span', { class: 'p' }, square(color({ project: f.project, loose: !f.project }), 'small'), h('span', null, f.repo, ' ', h('span', { class: 'faint' }, f.runner))))))))));
  }

  return {
    title: () => 'History',
    closes() {
      open = false;
      left = { address, s: { line: s.line, accounts: s.accounts, ts: s.reads ? null : s.ts, more: s.more, order: s.order, down: s.down } };
    },
    changes(ev) {
      if (ev === 'connection') changes = -1; // what did not arrive is asked for again
      if (ev === 'state') look();
    },
    beats: () => ++clock % 5 === 0,
    view() {
      const c = s.accounts;
      if (!c || !s.ts) return [headline('History.'), wentWrong(s)];
      const nothing = !c.rows.length && !s.ts.length && s.shows === 'all';
      if (nothing) return [headline('There are no jobs yet.', 'What has already finished is seen here.'), wentWrong(s), launch()];
      const { today } = c, max = Math.max(1, ...today.peers.map(m => m.n));
      return [
        headline(today.jobs ? `${count(today.jobs, 'job', 'jobs')} today, ${today.failures ? `${today.failures} with failures` : 'none with failures'}.` : 'No job today yet.', today.jobs ? (today.wait_s < 1 ? 'They started without waiting.' : `They waited ${lasts(today.wait_s * 1000)} on average.`) : ''),
        wentWrong(s),
        section('timeline', PERIODS[s.range][1], timeline(), selector('Period', Object.entries(PERIODS).map(([k, v]) => [k, v[2]]), s.range, r => { s.range = r; s.line = null; putAddress(); line(); repaint(); })),
        split(c.summary, c.blamed),
        section('finished', 'Finished', [s.ts.length ? h('ul', { class: 'list' }, s.ts.map(row)) : h('p', { class: 'note' }, s.shows === 'failed' ? 'None has failed.' : 'None, of the ones that still keep their output.'), s.more && h('div', null, button('See more', more))],
          selector('Which ones', [['all', 'All'], ['failed', 'Only the ones that fail']], s.shows, v => { s.shows = v; s.reads = true; putAddress(); finished(); repaint(); })),
        h('div', { class: 'columns', key: 'accounts' },
          section('heaviest', 'What reserves the most cores in 7 days', c.rows.length ? table(c.rows) : h('p', { class: 'note' }, 'Nothing in the last 7 days.'), null, 'large'),
          section('workers', 'Who has worked today', h('ul', { class: 'workers' }, today.peers.map(m => h('li', { key: m.key }, h('div', null, h('span', null, m.name), h('span', null, m.n)), h('div', { class: 'length', 'aria-hidden': 'true', style: { width: m.n / max * 100 + '%', 'min-width': m.n ? '2px' : '0' } })))), null, 'small')),
      ];
    },
  };
}
