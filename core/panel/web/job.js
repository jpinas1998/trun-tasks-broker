// A job: how it ended, what fails, the output, the journey and the command (R-8 and R-9).
import { h, live, api, post, button, headline, section, square, color, who, whatItDoes, lasts, elapsed, hour, date, isToday, upper, stop, nameOf, machine, copy, list, thousands, attempt, wentWrong, repaint, go, count, withCommands, cancel, cancelling, focusOn } from '/base.js';
import { Output } from '/output.js';

const empty = t => !t || t.startsWith('0001');
const lasted = t => new Date(t.t_end) - new Date(t.t_start);
const took = ms => ms < 100 ? 'less than 0.1 s' : lasts(ms);
const tests = n => count(n, 'test', 'tests');

// waits explains why a job is still in the queue, with names and not with numbers (0003, R-7), and what
// it shares with the one it waits for (0016, R-12).
export function waits(reason, from) {
  if (!reason) return 'About to start';
  const forOne = n => { const t = live.snapshot?.jobs.find(t => t.from === from && t.id === Number(n)); return t ? `Waiting for ${who(t)}` : 'Waiting for another job'; };
  let m;
  if (m = /^(.+?) cannot now: (.+)$/.exec(reason)) { // said by that machine, of the jobs it has
    const [, name, why] = m, o = /^waits for [^:]+?( of [^:]+?)? on [^:]+: (.+)$/.exec(why);
    if (o) return `Waiting for another job${o[1] || ''} on ${name}: ${o[2]}`;
    if (m = /^it waits behind .+?\)( of .+)?$/.exec(why)) return `Waiting for its turn on ${name}${m[1] ? `, behind a job${m[1]}` : ''}`;
    return why.includes(name) || why.startsWith('spacing') ? waits(why, from) : reason;
  }
  if (m = /#(\d+)(?: \([^)]*\))?(?:(?: of [^:]+?)? on [^:]+: (.+))?/.exec(reason)) return forOne(m[1]) + (m[2] ? `: ${m[2]}` : '');
  if (m = /^another job .* on (.+)$/.exec(reason)) return `Waiting for another job on ${m[1]}`;
  if (m = /^(?:not enough cores free|no free cores) on (.+) \(/.exec(reason)) return `Not enough free cores on ${m[1]}`; // the second one, of 0.2
  if (m = /^the jobs on (.+) already have/.exec(reason)) return `The jobs on ${m[1]} already have twice its cores for trun`;
  if (m = /^CPU held back on (.+) \((.+)\)$/.exec(reason)) return `The CPU of ${m[1]} is at ${m[2]}`;
  if (m = /^asks for room on (.+)$/.exec(reason)) return `Going to ${m[1]}`;
  if (reason.startsWith('spacing')) return 'About to start';
  if (reason.startsWith('waits for ')) return reason.replace(/ \([^)]*\)/g, '').replace('waits', 'Waiting');
  return upper(reason);
}

// withCores is what a job was granted and, if it is less, what it is expected to use (0009, R-8).
export const withCores = (n, taken, about = 'about') => count(n, 'core', 'cores') + (taken < n ? `, ${about} ${taken}` : '');

// Another machine may run some of the files of a test suite (0015, R-18). bothOf names the two.
export const helperOf = t => t.help && nameOf(t.help.key, t.help.machine);
export const bothOf = (t, n) => list([n, helperOf(t)].filter(Boolean));
const helping = t => t.live && empty(t.help.t_end);
const ran = n => n.passed + n.failed;
// between says that the result is the sum of what the two ran: it is not if the suite was repeated whole.
const between = ({ help: x, tests: r }) => x && r && ran(x.tests) > 0 && x.main.passed + x.tests.passed === r.passed && x.main.failed + x.tests.failed === r.failed;

// ending says in a few words how it finished, for the lists.
export function ending(t) {
  const r = t.tests;
  if (empty(t.t_start)) return 'Did not start';
  if (t.state === 'cancelled') return 'Cancelled';
  if (t.state === 'timeout') return 'Ran out of time';
  if (t.state === 'cut_off') return 'Cut off';
  if (t.state === 'abandoned') return 'Left the queue';
  if (r && r.passed + r.failed === 0) return 'No tests';
  if (r?.failed) return `${thousands(r.failed)} of ${thousands(r.passed + r.failed)} ${r.failed === 1 ? 'fails' : 'fail'}`;
  if (t.state !== 'ok') return `Code ${t.exit_code ?? '?'}`;
  return r ? count(r.passed, 'passes', 'pass') : 'Fine';
}

const skips = n => count(n, 'is', 'are') + ' skipped';

// deadline says when it was stopped: "after 10 minutes".
function deadline(s) {
  s = Number(s);
  for (const [n, one] of [[3600, 'hour'], [60, 'minute'], [1, 'second']]) {
    if (s % n === 0 && (n > 1 || s < 120)) return `after ${count(s / n, one, one + 's')}`;
  }
  return `after ${lasts(s * 1000)}`;
}

// ended are the two sentences at the top.
function ended(t) {
  const where = t.machine || nameOf(t.machine_key, 'that machine'), r = t.tests, had = () => `It had been running for ${lasts(lasted(t))}.`;
  if (empty(t.t_start)) {
    const m = t.journey?.find(e => e.phase === 'wait')?.text;
    const why = m && waits(m, t.from), q = why?.startsWith('Waiting') ? `It was ${why[0].toLowerCase()}${why.slice(1)}` : why && `It was waiting: ${/^CPU/.test(why) || named(why, '') ? why : why[0].toLowerCase() + why.slice(1)}`;
    return ['It never started.', stop(q) || (t.exit_code === 127 ? 'That program cannot be found.' : 'It was taken off the queue.')];
  }
  switch (t.state) {
    case 'cancelled': return [t.cancelled_from ? `Cancelled from ${t.cancelled_from}.` : 'Cancelled.', had()];
    case 'abandoned': return ['It left the queue while it waited to be repeated.', `The first time it ran for ${lasts(lasted(t))}.`];
    case 'timeout': return [`It was stopped ${deadline(t.maximum || Math.max(1, Math.round(lasted(t) / 1000)))}.`, 'It is the maximum set by whoever launched it, with --timeout.'];
    case 'cut_off': return [`The connection with ${t.relaunched_from || where} was cut off.`, t.repeatable ? 'Twice, and it could not go on on another machine.' : 'It is not known whether it finished, and a script is not repeated by itself.'];
  }
  if (r && r.passed + r.failed === 0) return ['No test was run.', r.skipped ? `${skips(r.skipped)}. Check the filter or the path.` : 'Check the filter or the path.'];
  if (r?.failed) return [`${tests(r.failed)} ${r.failed === 1 ? 'fails' : 'fail'}.`, `${r.passed === 0 ? 'None passes' : count(r.passed, 'passes', 'pass')}${r.skipped ? ` and ${skips(r.skipped)}` : ''}.`];
  const pass = r && `${tests(r.passed)} ${r.passed === 1 ? 'passes' : 'pass'}`;
  if (t.state !== 'ok') return [`It failed with code ${t.exit_code ?? '?'}.`, r ? `${pass}, but the command did not end well.` : ''];
  if (r) return [`${pass}.`, r.skipped ? `${skips(r.skipped)}.` : ''];
  return [`It ended well in ${took(lasted(t))}.`, ''];
}

const nth = n => n + (n % 100 >= 11 && n % 100 <= 13 ? 'th' : ['th', 'st', 'nd', 'rd'][n % 10] || 'th');

function alive(t, v) {
  if (t.state === 'queued') return [stop(waits(t.reason, t.from)), t.position ? `It is ${nth(t.position)} in the queue.` : ''];
  const n = nameOf(v?.peer || t.machine_key, t.machine);
  const state = v?.state || t.state;
  if (state === 'copying') return [`Copying the code to ${n}.`, ''];
  if (state === 'installing') return [`Installing dependencies on ${n}.`, 'It is only needed when they change.'];
  const both = v?.helper ? list([n, nameOf(v.helper)]) : n;
  return [`Running for ${elapsed(Date.now() - new Date(v?.started_at || t.t_start))} on ${both}.`, v?.helper ? 'They share out its files.' : ''];
}
const sentences = (t, v) => t.live ? alive(t, v) : ended(t);

const agent = t => /^agent: (.+)$/.exec(t.origin)?.[1];
function asked(t) {
  const from = nameOf(t.from, 'a machine that is no longer here');
  if (agent(t)) return `${agent(t)} asked for it from ${from}`;
  return t.origin === 'panel' ? `It was relaunched from the panel, on ${from}` : `It was launched in the terminal of ${from}`;
}

// howItWent says where it ran and when it finished. One that was stopped or cut off was not
// "done" by anybody.
function howItWent(t) {
  const at = `${isToday(t.t_end) ? '' : `on ${date(t.t_end)} `}at ${hour(t.t_end)}.`;
  if (t.state !== 'ok' && t.state !== 'failed') return `. It was running on ${bothOf(t, t.machine || 'that machine')} and was ${t.state === 'cut_off' ? 'cut off' : 'stopped'} ${at}`;
  const h = helperOf(t), did = t.machine_key && t.machine_key === t.from ? `, which did it${h ? ` with ${h}` : ''}` : `${h ? ',' : ''} and ${bothOf(t, t.machine || 'that machine')} did it`;
  return `${did} in ${took(lasted(t))}. It finished ${at}`;
}

function journey(t, v) {
  const rs = t.journey || [], several = new Set(rs.map(e => e.peer).filter(Boolean)).size > 1;
  const noStop = n => typeof n === 'string' && !/[.!?…] /.test(n) ? n.replace(/\.$/, '') : n; // a single sentence goes without it
  const one = (what, ms, note, key, says) => h('li', { key }, h('span', null, h('span', null, what), h('span', null, says || (ms != null && ms >= 0 ? lasts(ms) : ''))), note && h('span', null, noStop(note)));
  const granted = t.cores_granted && `With ${withCores(t.cores_granted, t.cores_taken, 'expected to use about')}`;
  const x = t.help, helped = x && !empty(x.t_start) && (helping(t)
    ? one(`${helperOf(t)} joined`, null, `With ${count(x.cores, 'core', 'cores')}, because it had room that nobody wanted`, 'help', `${elapsed(new Date(x.t_start) - new Date(t.t_start))} later`)
    : one(`${helperOf(t)} helped`, new Date(x.t_end) - new Date(x.t_start), `With ${count(x.cores, 'core', 'cores')}`, 'help'));
  if (!rs.length) { // running: it has not told it yet
    const from = v?.started_at || t.t_start, began = !empty(from);
    return [one('Queued', (began ? new Date(from) : Date.now()) - new Date(t.t_queued), !began && stop(waits(t.reason, t.from))),
      t.machine && one(`Given to ${t.machine}`, null, granted), helped];
  }
  const on = e => several && e.peer ? ` on ${e.peer}` : '';
  const said = e => e.text && rs.some(x => x !== e && x.text?.includes(e.text)); // it is not said twice
  const last = rs.findLastIndex(e => e.phase === 'run');
  return [...rs.flatMap((e, i) => i === last ? [stage(e, i), helped] : [stage(e, i)]), agent(t) && !empty(t.t_start) && one(`Returned to ${agent(t)}`, null, t.tests?.failed ? 'With the failures' : '', 'end')];
  function stage(e, i) {
    const note = e.text && stop(upper(e.text));
    switch (e.phase) {
      case 'wait': return one('Queued', e.ms, e.text && stop(waits(e.text, t.from)), i);
      case 'given': return one(`Given to ${e.peer}`, null, !said(e) && note, i);
      case 'copy': return one(e.text ? `The code could not be copied to ${e.peer}` : 'Code copied' + (several ? ` to ${e.peer}` : ''), e.ms, note || 'Your branch is not touched.', i);
      case 'dependencies': return one('Dependencies' + on(e), e.ms, 'Installed: they had changed.', i);
      case 'run': return one('Run' + on(e), e.ms, i === last && granted ? granted : /^exit [1-9]/.test(e.text) && `It exited with code ${e.text.slice(5)}.`, i);
      case 'cut': return one(`The connection with ${e.peer} was cut off`, e.ms, '', i);
      case 'missing': return one(`It could not on ${e.peer}`, e.ms, note, i);
    }
    return h('li', { key: i, class: 'remark' }, h('p', null, withCommands(stop(e.text))));
  }
}

// whoRan is how many tests each machine ran. Until the job ends it is not known.
function whoRan(t) {
  const both = [[t.machine || nameOf(t.machine_key), t.cores_granted, ran(t.help.main)], [helperOf(t), t.help.cores, ran(t.help.tests)]], max = Math.max(1, ...both.map(x => x[2]));
  return section('who', 'Who ran the tests', h('ul', { class: 'workers' }, both.map(([name, cores, n]) => h('li', { key: name }, h('div', null, h('span', null, name, ' ', h('span', { class: 'faint' }, count(cores, 'core', 'cores'))), h('span', null, thousands(n))),
    h('div', { class: 'length', 'aria-hidden': 'true', style: { width: n / max * 100 + '%' } })))));
}

// partial says that the output does not tell the whole of a job that two machines ran.
const partial = t => !t.live ? `Each ${t.runner} only counts its own part. The total is the one at the top.`
  : `It is what ${t.machine} writes. ${helping(t) ? `What ${helperOf(t)} writes` : `If ${helperOf(t)} ran any test, what it wrote`} is added at the end.`;

// fellBack begins with the machine that could not, if it says so: its name takes no capital.
const named = (s, end) => live.snapshot.peers.some(m => s.startsWith(m.name + end));
const fellBack = s => named(s, ': ') ? `On ${s}` : upper(s);
const WITHOUT = {
  deleted: () => 'The output was deleted by the clean-up.',
  offline: t => `The output is on ${nameOf(t.from)}, which is offline.`,
  not_there: () => 'The output was on a machine that is no longer linked.',
};

export function job(key, id) {
  id = Number(id);
  const s = { t: null, error: '', missing: '', exists: false, offline: false, confirm: '', rerun: '' };
  const out = new Output(key, id);
  const base = `/jobs/${encodeURIComponent(key)}/${id}`;
  let seen = '', was = machine(key)?.state, open = true, asking = false, again = false;
  const inSnapshot = () => live.snapshot?.jobs.find(t => t.from === key && t.id === id);

  async function bring() {
    if (asking) { again = true; return; }
    asking = true;
    try {
      const before = s.t, t = await api(base);
      if (!open) return;
      const back = s.offline;
      s.t = t;
      s.missing = '';
      s.offline = false;
      const running = t.live && t.state !== 'queued';
      if (before?.live && !t.live) s.confirm = ''; // there is nothing left to cancel
      if (t.no_output) return;
      if (!before || back || before.no_output || out.present === null || running && out.whole) out.load(running);
      else if (!t.live) out.ends();
    } catch (e) {
      if (e.code === 'offline') s.offline = true;
      else if (!s.t || e.code === 'not_there') { s.missing = e.message; s.exists = e.code !== 'not_there'; }
    } finally {
      asking = false;
      if (again && open) { again = false; bring(); }
      repaint();
    }
  }
  bring();

  const halt = () => { s.confirm = ''; focusOn('cancel'); cancel(key, id, s); };
  const no = b => button('No', () => { s.confirm = ''; focusOn(b); repaint(); }, '', { key: 'no' });
  const rerun = () => attempt(async () => {
    s.confirm = '';
    s.rerun = 'Relaunching';
    try {
      const n = await post(base + '/rerun');
      go(`/jobs/${n.peer}/${n.id}`);
    } finally { s.rerun = ''; }
  }, s);

  function buttons(t) {
    const r = [];
    if (s.offline) return r; // until it comes back nothing can be asked of it
    if (!t.no_output && out.present) r.push(button('Download the output', () => out.download(s), '', { key: 'download' }));
    if (t.live) {
      const going = cancelling(key, id);
      if (!s.confirm) r.push(button(going ? 'Cancelling…' : 'Cancel', () => { if (going) return; s.confirm = 'cancel'; repaint(); }, 'primary', { key: 'cancel', id: 'cancel', 'aria-disabled': going ? 'true' : null }));
      else r.push(button('Cancel the job', halt, 'danger', { key: 'halt', onCreate: el => queueMicrotask(() => el.focus()) }), no('cancel'));
    } else if (s.confirm) {
      r.push(button('Relaunch it', rerun, 'primary', { key: 'repeat', onCreate: el => queueMicrotask(() => el.focus()) }), no('rerun'));
    } else {
      const prevents = t.no_relaunch || (!live.connected && 'trun does not answer.');
      r.push(button(s.rerun || 'Relaunch', () => {
        if (prevents || s.rerun) return;
        if (t.repeatable) return rerun();
        s.confirm = 'rerun';
        repaint();
      }, 'primary', { key: 'rerun', id: 'rerun', 'aria-disabled': prevents || s.rerun ? 'true' : null, 'aria-describedby': prevents ? 'why' : null }));
    }
    return r;
  }

  return {
    cls: 'wide',
    title: () => s.t ? `${sentences(s.t, inSnapshot())[0].replace(/\.$/, '')} · ${who(s.t)}` : 'A job',
    beats: () => s.t?.live,
    closes() { open = false; out.close(); },
    changes(ev) {
      if (ev === 'connection' && live.connected) {
        if (!out.whole) out.again(0);
        return bring();
      }
      if (ev !== 'state' || !s.t && !s.missing && !s.offline) return;
      const v = JSON.stringify(inSnapshot() || null), e = machine(key)?.state;
      if (v !== seen && (s.t?.live || v !== 'null') || s.t?.live && v === 'null' || e !== was) bring(); // if its machine leaves or comes back, what can be done changes
      seen = v;
      was = e;
    },
    view() {
      const t = s.t, v = inSnapshot();
      const away = [`There is no connection with ${nameOf(key, 'its machine')}.`, t ? 'It is not known how this job is going.' : 'This job was launched there. It will be seen when it comes back.'];
      const toHistory = () => h('div', { class: 'foot' }, h('a', { href: '/history', class: 'button primary' }, 'See the history'));
      if (!t && s.offline) return [headline(...away), toHistory()];
      if (!t && s.exists && !live.connected) return [headline('It cannot be seen now.', 'It will be seen as soon as trun comes back.')];
      if (!t) return s.missing ? [headline(s.exists ? 'It cannot be seen now.' : 'That job is not here.', stop(upper(s.missing))), toHistory()] : [headline(' ')];
      const [a, b] = s.offline ? away : sentences(t, v), failures = t.tests?.failures || [], running = t.live && t.state !== 'queued' && !s.offline;
      out.mark(failures);
      const done = !t.live && !empty(t.t_start);
      const tail = t.bad && !failures.length && t.state === 'failed' && out.present && out.total > 25 ? out.last(20) : []; // if it is short, all of it is already seen
      const left = (t.tests?.failed || 0) - failures.length;
      const why = !t.live && t.no_relaunch;
      const commands = [t.cmd_original, t.cmd_final];
      return [
        headline(a, b, buttons(t)),
        h('div', { class: 'intro', key: 'intro' }, square(color(t)), h('div', { class: 'notes' },
          h('p', null, h('b', null, t.loose ? `${t.repo}, ${whatItDoes(t)}.` : `${whatItDoes(t)} in ${who(t)}.`), ' ', asked(t), done ? howItWent(t) : '.'),
          t.relaunched_from && t.state !== 'cut_off' && h('p', null, `The connection with ${t.relaunched_from} was cut off and trun relaunched it on ${t.machine}.`),
          t.repeated_from && h('p', null, `It ran on ${t.repeated_from} first, and was repeated on ${t.machine} to check it. The result on ${t.machine} counts.`),
          t.local_fallback && !t.relaunched_from && h('p', null, 'It ran where it was launched. ', withCommands(stop(fellBack(t.local_fallback)))),
          s.confirm && !t.live && h('p', { class: 'strong', role: 'status' }, 'It is a script: relaunching it repeats whatever it does.'),
          why && h('p', { id: 'why' }, `It cannot be relaunched. ${stop(why)}`),
          wentWrong(s))),
        h('div', { class: 'columns', key: 'body' },
          h('div', { class: 'large stack' },
            failures.length > 0 && section('failures', 'What fails', [h('ul', { class: 'list failures' }, failures.map((f, i) => {
              const place = f.file + (f.line ? `:${f.line}` : '');
              return h('li', { key: i }, h('span', null, h('span', { class: 'strong' }, f.test || f.file), f.message && h('span', { class: 'mono' }, f.message), h('span', { class: 'faint' }, place)), copy(place, 'Copy the path'));
            })), left > 0 && h('p', { class: 'note' }, `And ${left} more, in the output.`)]),
            tail.length > 0 && section('ending', 'How it ended', h('pre', { class: 'output', tabindex: '0', 'aria-label': 'End of the output' }, tail.join('\n'))),
            t.live && t.state === 'queued' && !out.present && section('output', 'Output', h('p', { class: 'note' }, 'It will come out here as soon as it starts.')),
            !t.no_output && out.present !== null && (running || !t.live || out.present) && section('output', (out.live || running) && !s.offline ? ['Output ', h('span', { class: 'alive' }, square(color(t), 'small beats'), 'live')] : 'Output', [out.view(), out.present && (t.live ? t.help : between(t)) && h('p', { class: 'note', key: 'partial' }, partial(t))], out.present && out.finder()),
            WITHOUT[t.no_output] && !(t.live && t.no_output !== 'offline') && section('output', 'Output', h('p', { class: 'note' }, WITHOUT[t.no_output](t)))),
          h('aside', { class: 'small stack' },
            done && between(t) && whoRan(t),
            section('journey', 'Journey', h('ol', { class: 'list journey' }, journey(t, v))),
            section('command', 'Command', h('div', { class: 'command' }, h('div', null, h('p', { class: 'faint' }, agent(t) ? 'What the agent asked for' : 'What was asked for'), h('code', { class: 'mono' }, commands[0])),
              commands[1] && commands[1] !== commands[0] && h('div', null, h('p', { class: 'faint' }, running ? 'What is being run' : 'What was run'), h('code', { class: 'mono' }, commands[1])))))),
      ];
    },
  };
}
