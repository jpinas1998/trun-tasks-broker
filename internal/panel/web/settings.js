// Settings: they hold for all the machines and are saved by themselves (R-15, R-16 and R-25).
import { h, live, api, post, button, headline, attempt, wentWrong, repaint, copy, count, thousands, list, announce, leave, focusOn } from '/base.js';

export function settings() {
  const s = { saved: null, cpu: null, value: {}, bad: {}, deletes: null, counts: {}, sent: {}, text: '', notice: '', place: {} };
  let clears = null;
  const texts = () => api('/agents').then(x => { s.text = x.text; repaint(); }).catch(() => {});
  texts();

  // What happens with a setting is said in its row, which is where one is looking.
  const place = id => s.place[id] ||= { error: '' };
  const said = (id, t) => {
    s.saved = { id, t };
    announce(t);
    clearTimeout(clears);
    clears = setTimeout(() => { s.saved = null; repaint(); }, 4000);
  };
  const save = (id, settings, days) => attempt(async () => {
    await api('/config', 'PATCH', { settings, days }); // days: the ones with which what is deleted has been seen
    said(id, 'Saved');
  }, place(id));

  const placed = () => {
    const a = live.snapshot.settings, cpu = JSON.parse(a.cpu || '[85,70]');
    return { ...a, cpu, atOnce: JSON.parse(a.at_once || '"resource"') };
  };

  // The CPU limits are a single setting: if one reaches the other, it pushes it.
  function limit(i, v) {
    const p = [...(s.cpu || placed().cpu)];
    p[i] = v;
    if (i === 0) p[1] = Math.min(p[1], v - 5);
    else p[1] = Math.min(v, p[0] - 5);
    s.cpu = p;
    repaint();
  }
  const slider = (id, i, min, max) => {
    const v = (s.cpu || placed().cpu)[i];
    return h('span', { class: 'slider' }, h('input', { id, type: 'range', min, max, value: v, 'aria-valuetext': `${v} %`, oninput: e => limit(i, Number(e.target.value)),
      onchange: async () => { const p = s.cpu; if (p) { await save(id, { cpu: JSON.stringify(p) }); if (s.cpu === p) s.cpu = null; repaint(); } } }), h('output', { for: id }, `${v} %`));
  };

  // A field is saved on leaving it or with Enter. What is not valid is said and not saved.
  function field(id, unit, now, reads, leaves) {
    const bad = s.bad[id];
    if (s.sent[id] === now || place(id).error) delete s.sent[id]; // it holds already, or it could not be
    const ready = e => {
      const t = e.target.value.trim(), v = reads(t);
      if (typeof v === 'string') {
        s.value[id] = t;
        s.bad[id] = v;
        announce(v);
        return repaint();
      }
      delete s.bad[id];
      delete s.value[id];
      if (v !== now && v !== s.sent[id]) leaves(v);
      repaint();
    };
    return h('span', { class: 'field' }, h('input', { id, type: 'text', inputmode: 'decimal', autocomplete: 'off', value: s.value[id] ?? String(now), 'aria-invalid': bad ? 'true' : null, 'aria-describedby': bad ? id + '-bad' : null,
      oninput: e => { s.value[id] = e.target.value; }, onblur: ready, onkeydown: e => {
        if (e.key === 'Enter') ready(e);
        if (e.key === 'Escape') { delete s.value[id]; delete s.bad[id]; e.target.value = String(now); repaint(); }
      } }), h('span', null, unit));
  }
  const setting = (id, title, note, put, below) => h('div', { class: 'setting', key: id }, h('div', { class: 'says' },
    h('div', { class: 't' }, h(typeof put === 'function' ? 'span' : 'label', typeof put === 'function' ? null : { for: id }, title), s.saved?.id === id && s.value[id] === undefined && h('span', { class: 'faint' }, s.saved.t)), h('div', { class: 'faint' }, note)),
    h('div', { class: 'put' }, typeof put === 'function' ? put() : put), (s.bad[id] || place(id).error) && h('p', { class: 'full bad', id: id + '-bad' }, s.bad[id] || place(id).error), below);

  const seconds = t => {
    const v = Number(t.replace(',', '.'));
    return t !== '' && Number.isFinite(v) && v >= 0 ? v : 'Type a number of seconds, such as 1.5. It has not been saved.';
  };
  const days = t => /^\d+$/.test(t) && Number(t) >= 1 && Number(t) <= 365 ? Number(t) : 'Type from 1 to 365 days. It has not been saved.';

  // Keeping fewer days deletes: how much is counted and another click is asked for (R-15).
  const ROW = { log_days: 'logs', copy_days: 'copies' }, CLEANS = Object.keys(ROW);
  // When the question comes out, the field loses the focus and asks for the same again: it
  // counts once.
  const clean = (k, v) => s.deletes?.k === k && s.deletes.v === v ? void (s.value[ROW[k]] = String(v)) : attempt(async () => {
    const mine = s.counts[k] = {};
    // Of the other setting, the days in use: if it waits for a person, it is asked about apart.
    const d = CLEANS.map((l, i) => l === k ? v : inUse(i));
    const x = await api(`/cleanup?outputs=${d[0]}&copies=${d[1]}`);
    if (s.counts[k] !== mine) return;
    if (!x.removal) return save(ROW[k], { [k]: String(v) });
    if (s.deletes && s.deletes.k !== k) delete s.value[ROW[s.deletes.k]]; // the other one is left unanswered
    s.deletes = { k, v, x };
    s.value[ROW[k]] = String(v);
  }, place(ROW[k]));

  function isDeleted(x, would) {
    const what = [x.outputs && count(x.outputs, 'output', 'outputs').replace(/^\d+/, n => thousands(Number(n))), x.copies && count(x.copies, 'copy of your code', 'copies of your code')].filter(Boolean);
    const where = x.peers > 1 ? ` on ${x.peers} machines` : '';
    const without = x.without?.length ? ` ${list(x.without)} ${x.without.length === 1 ? 'is' : 'are'} offline: ${x.without.length === 1 ? 'it' : 'they'} will do it on coming back.` : '';
    if (!what.length) return (would ? 'Nothing would be deleted now.' : 'Nothing is deleted now, but from today less time will be kept.') + without;
    return `${list(what)} ${would ? 'would' : 'will'} be deleted${where}.${without}`;
  }

  function confirm(x, says, yes, no) {
    return h('div', { class: 'full box raised', role: 'alertdialog', 'aria-label': 'Confirm', key: 'confirm' }, says, h('div', { class: 'actions' }, x.outputs || x.copies || x.without?.length ? button('Delete', yes, 'danger') : button('Save', yes, 'primary'), button('No', no, '', { onCreate: s.deletes?.x === x ? el => queueMicrotask(() => el.focus()) : null })));
  }
  const lowered = k => s.deletes?.k === k && confirm(s.deletes.x, h('p', null, isDeleted(s.deletes.x)), () => { const { v } = s.deletes; s.deletes = s.counts[k] = null; delete s.value[ROW[k]]; s.sent[ROW[k]] = v; focusOn(ROW[k]); save(ROW[k], { [k]: String(v) }, CLEANS.map(l => l === k ? v : 0)); }, () => { s.deletes = s.counts[k] = null; s.value = {}; focusOn(ROW[k]); repaint(); });

  // What somebody else has asked for (an agent, the file or a group that keeps less) and waits
  // for a person. trun does not know who it was.
  function pending() {
    const which = live.snapshot.peers.filter(m => m.cleanup?.asks);
    if (!which.length) return null;
    const p = [asks(0), asks(1)], one = which.length === 1;
    const things = (days, lower) => list(['outputs', 'copies of your code'].map((t, i) => lower(i) && `${t}, ${count(days[i], 'day', 'days')}`).filter(Boolean));
    const sum = k => which.filter(m => m.state !== 'down').reduce((n, m) => n + (m.cleanup[k] || 0), 0);
    const x = { outputs: sum('outputs'), copies: sum('copies'), peers: which.filter(m => m.cleanup.outputs || m.cleanup.copies).length, without: which.filter(m => m.state === 'down').map(m => m.name) };
    const keeps = ({ cleanup: { uses } }) => things(uses, i => p[i] < uses[i]);
    const answers = (yes, t) => () => { focusOn(); attempt(async () => { await post('/cleanup', { yes, days: p }); said('top', t); }, place('top')); };
    return confirm(x, [h('p', { key: 'asks' }, `Somebody has asked to keep less time: ${things(p, i => which.some(m => p[i] < m.cleanup.uses[i]))}. ${one ? `Now it keeps ${keeps(which[0])}. ${isDeleted(x, true)} ` : ''}Until you decide, nothing extra is deleted.`),
      !one && h('ul', { class: 'list', key: 'machines' }, which.map(m => h('li', { class: 'pair', key: m.key }, h('span', null, m.name), h('span', null, `It keeps ${keeps(m)}. ${m.state === 'down' ? 'It is offline: it will do it on coming back.' : isDeleted({ ...m.cleanup, peers: 1 }, true)}`))))], answers(true, 'Saved'), answers(false, 'It stays as it was'));
  }

  // While it waits for somebody to decide, the field shows the days that hold now.
  const asks = i => Number(live.snapshot.settings[CLEANS[i]]);
  const inUse = i => Math.max(asks(i), ...live.snapshot.peers.map(m => m.cleanup?.asks ? m.cleanup.uses[i] : 0));
  const requested = i => s.deletes?.k !== CLEANS[i] && inUse(i) > asks(i) && h('p', { class: 'full faint', key: 'requested' }, `Requested: ${count(asks(i), 'day', 'days')}, not confirmed.`);

  const putNotice = yes => attempt(async () => {
    s.notice = yes ? 'Adding it…' : 'Removing it…';
    repaint();
    try {
      const r = await post('/hook', { yes }), bad = r.filter(x => x.error);
      if (bad.length) throw new Error(bad.map(x => `${x.peer}: ${x.error}`).join('. '));
      said('claude', yes ? 'Notice added' : 'Notice removed');
    } finally { s.notice = ''; }
  }, place('claude'));

  function claude() {
    const ms = live.snapshot.peers.filter(m => m.claude.folders), withIt = ms.filter(m => m.claude.with === m.claude.folders).length;
    const alive = ms.filter(m => m.state !== 'down'), missing = alive.some(m => m.claude.with < m.claude.folders), some = alive.some(m => m.claude.with);
    const folders = ms.reduce((n, m) => n + m.claude.folders, 0), done = ms.reduce((n, m) => n + m.claude.with, 0);
    const where = !ms.length ? 'No connected machine has Claude Code.' : `It is on ${withIt} of ${count(ms.length, 'machine', 'machines')}${folders > ms.length ? `, in ${done} of their ${folders} folders` : ''}.`;
    return setting('claude', 'Notice in Claude Code', `If an agent launches tests on its own, trun tells it how to ask for a turn. ${where}`, () => [missing && button(s.notice || (ms.length > 1 ? 'Add to all' : 'Add it'), () => putNotice(true), '', { key: 'add' }), some && button(!missing && s.notice || (ms.length > 1 ? 'Remove from all' : 'Remove it'), () => putNotice(false), '', { key: 'remove' })]);
  }

  const choose = (id, options, now, k) => h('select', { id, value: now, onchange: e => save(id, { [k]: e.target.value }) }, options.map(([v, t, off]) => h('option', { value: v, key: v, disabled: off }, t)));
  const group = (id, t, ...xs) => h('section', { 'aria-labelledby': id, key: id }, h('h2', { id }, t), xs);

  return {
    title: () => 'Settings',
    cls: 'settings',
    changes: ev => ev === 'connection' && live.connected && !s.text && texts(),
    view() {
      const f = live.snapshot, a = placed(), late = f.behind?.length > 0 && a.atOnce !== 'resource', several = [...new Set([2, 3, ...(a.atOnce > 1 ? [a.atOnce] : [])])].map(n => [String(n), `${n} per repo`]);
      return [
        headline('Settings.', f.peers.length > 1 ? 'They hold for all your machines.' : 'They will hold for all your machines.', h('span', { class: 'faint' }, s.saved?.id === 'top' && s.saved.t)),
        wentWrong(place('top')),
        f.config && h('section', { class: 'box', role: 'status', key: 'config' }, h('h2', { class: 'minor' }, 'config.toml has an error'), h('p', { class: 'mono' }, f.config), h('p', { class: 'note' }, 'The previous settings still apply. Correct it and it will be applied by itself.')),
        pending(),
        group('g1', 'When a job gets in',
          setting('high', 'A machine stops taking them', 'When its CPU goes over this, counting what you do.', slider('high', 0, Math.min(50, a.cpu[0]), 100)),
          setting('low', 'It takes them again', 'When it goes below this.', slider('low', 1, Math.min(30, a.cpu[1]), 100)),
          setting('at-once', 'At once, on the same machine', `Two jobs that use the same, like a database, always wait for each other.${late ? ` The first option needs this version of trun on ${list(f.behind)}.` : ''}`, choose('at-once', [['"resource"', 'All that do not clash', late], ['"repo"', 'One per repo'], ['"worktree"', 'One per worktree'], ...several], a.atOnce === 1 ? '"repo"' : JSON.stringify(a.atOnce), 'at_once')),
          setting('spacing', 'Pause between two jobs', 'It gives time to see how much the first one uses.', field('spacing', 's', Number(a.pause_s), seconds, v => save('spacing', { pause_s: String(v) })))),
        group('g2', 'While you use the machine', setting('cede', 'Without being noticed', 'Jobs give way to whatever you are doing.', choose('cede', [['auto', 'Automatic'], ['discreet', 'Always as discreet as possible'], ['power', 'At full power']], a.cede, 'cede'))),
        group('g3', 'Agents', claude(), setting('others', 'Other agents', 'A short text to paste into your AGENTS.md.', () => s.text && copy(s.text, 'Copy the text'))),
        group('g4', 'Clean-up',
          setting('logs', 'Output of the jobs', 'After that it is deleted by itself. The history stays.', field('logs', 'days', inUse(0), days, v => clean('log_days', v)), [requested(0), lowered('log_days')]),
          setting('copies', 'Copies of your code', 'The ones that are not used are deleted from the other machines.', field('copies', 'days', inUse(1), days, v => clean('copy_days', v)), [requested(1), lowered('copy_days')])),
        group('g5', 'This browser', setting('session', 'Panel session', 'It lasts 30 days. To get in again, run trun panel.', () => button('Close the session', () => attempt(async () => { await api('/session', 'DELETE'); leave(); }, place('session'))))),
      ];
    },
  };
}
