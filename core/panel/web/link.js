// Link: choosing, a single "yes", and how each machine is going (R-14).
import { h, live, api, post, button, link as anchor, headline, stroke, copy, attempt, wentWrong, repaint, list, upper, stop, color, withCommands, announce, focusOn, count } from '/base.js';
import { device, via } from '/now.js';

const SITUATION = { // the same words as `trun link`
  wifi: 'On your same Wi-Fi', tailscale: 'Over Tailscale', no_trun: 'It does not have trun yet', off: 'Switched off', linked: 'Already linked',
  no_answer: 'No answer: check its firewall', version: 'Its trun is too old', closed: 'It does not accept: it has to be linked from there',
};
const PHASE = { connecting: 'Connecting', linking: 'Linking', testing: 'Testing the connection', wait: 'Accept it on that machine, because it was not installed from this one' };
const MISSING = {
  install: ['Tailscale is missing on this machine.', ['Install Tailscale.', 'Sign in with the same account as on the others.', 'Come back here: the list appears by itself.'], ['Download Tailscale', 'https://tailscale.com/download']],
  session: ['You have to sign in to Tailscale.', ['Open Tailscale on this machine, or run `tailscale up`.', 'Sign in with the same account as on the others.', 'Come back here: the list appears by itself.']],
  approve: ['This machine has to be approved.', ['Open the Tailscale console, with your account.', 'Approve this machine on the list.', 'Come back here: the list appears by itself.'], ['Open the Tailscale console', 'https://login.tailscale.com/admin/machines']],
  start: ['Tailscale is stopped on this machine.', ['Open it, or run `tailscale up`.', 'Come back here: the list appears by itself.']],
};

export function link() {
  const s = { error: '', v: null, chosen: null, preview: null, watching: !!live.link?.active, line: '', sending: false };
  const installs = new URLSearchParams(location.search).has('install');
  let open = true, last = 0, looking = false, wasGoing = s.watching;

  async function look() {
    if (looking || installs) return;
    looking = true;
    try {
      const v = await api('/link');
      if (!open) return;
      s.v = v;
      s.error = '';
      const free = v.peers.filter(canBe);
      if (s.chosen === null && free.length) s.chosen = new Set(free.map(e => e.id));
      if (v.progress.active) s.watching = true;
      foresee();
    } catch (e) { if (!s.v) s.error = stop(upper(e.message)); }
    last = Date.now();
    looking = false;
    repaint();
  }
  const canBe = e => e.state === 'wifi' || e.state === 'tailscale';
  const ticked = () => (s.v?.peers || []).filter(e => canBe(e) && s.chosen?.has(e.id)).map(e => e.id);

  // What is going to happen is shown before the "yes" (0002, R-8 and R-9).
  async function foresee() {
    const ids = ticked();
    s.preview = null;
    if (ids.length) {
      const p = await post('/link/preview', { ids }).catch(() => null);
      if (open && ids.join() === ticked().join()) s.preview = p;
    }
    repaint();
  }
  const tick = (e, yes) => { s.chosen ||= new Set(); yes ? s.chosen.add(e.id) : s.chosen.delete(e.id); foresee(); repaint(); };
  const begin = ids => attempt(async () => {
    s.sending = true;
    try {
      await post('/link/start', { ids }); // how it goes is told by the connection, in order
    } finally { s.sending = false; }
  }, s);

  const line = () => api('/install').then(x => { s.line = x.line; s.error = ''; }).catch(e => { s.error = stop(upper(e.message)); }).finally(repaint);
  const bring = installs ? line : look;
  bring();

  const back = (t = 'Cancel') => anchor(t, live.snapshot.peers.length > 1 ? '/machines' : '/', 'plain');

  function install() {
    return [headline('Install trun on the other machine.', 'Paste a line in its terminal.'), wentWrong(s),
      h('section', { class: 'section', key: 'line' }, h('div', null, h('h2', { class: 'minor' }, 'Mac or Linux'), h('p', { class: 'note' }, 'In the Terminal app.')), s.line ? h('div', { class: 'line' }, h('code', { tabindex: '0' }, s.line), copy(s.line)) : !s.error && h('p', { class: 'note' }, 'Preparing it…')),
      h('section', { key: 'win' }, h('h2', { class: 'minor' }, 'Windows'), h('p', { class: 'note' }, 'It comes after Mac and Linux.')),
      h('p', { class: 'note', key: 'note' }, 'This machine gives it, without going through any website. It asks for no administrator permission. It needs Tailscale with your account.'),
      h('div', { class: 'foot', key: 'foot' }, anchor('Done', '/link', 'primary'), anchor('Cancel', '/link', 'plain'))];
  }

  function lacks(why, text) {
    const [t, steps, e] = MISSING[why] || [stop(text), ['Solve it and come back here: the list appears by itself.']];
    return [headline(t, 'trun finds your machines with it.'), h('ol', { class: 'numbered', key: 'steps' }, steps.map(p => h('li', null, withCommands(p)))),
      h('div', { class: 'foot', key: 'foot' }, e && anchor(e[0], e[1], 'primary', { target: '_blank', rel: 'noreferrer' }), back())];
  }

  function choose() {
    const es = s.v.peers, ids = ticked(), free = es.filter(canBe), p = s.preview;
    const order = { wifi: 0, tailscale: 0, no_trun: 1, version: 1, closed: 2, no_answer: 2, off: 3, linked: 4 };
    if (!es.length) return [headline('Only this machine is seen.', 'It is the only one in your Tailscale account.'), h('p', { class: 'note' }, 'Sign in with the same account on the others and install trun on them. They will appear here by themselves.'), h('div', { class: 'foot' }, anchor('Install trun on another machine', '/link?install', 'primary'), back('Back'))];
    return [headline(free.length ? 'Which machines shall we link?' : 'There is none to link now.', free.length ? 'These are the ones in your account.' : 'New ones come out here by themselves.'), wentWrong(s),
      h('ul', { class: 'list choose', key: 'list' }, [...es].sort((a, b) => order[a.state] - order[b.state] || a.name.localeCompare(b.name)).map(e => {
        const win = e.system === 'windows' && e.state === 'no_trun';
        const below = win ? 'Windows comes later' : SITUATION[e.state] + (e.with?.length && canBe(e) ? `, with ${list(e.with)}` : '');
        const what = h('span', null, h('span', { class: 't' }, e.name), h('span', { class: 'faint' }, below));
        if (canBe(e)) return h('li', { key: e.id }, h('label', null, h('input', { type: 'checkbox', checked: s.chosen?.has(e.id), onchange: x => tick(e, x.target.checked) }), what));
        return h('li', { key: e.id }, h('div', { class: 'no' }, what, !win && (e.state === 'no_trun' || e.state === 'version') && anchor(e.state === 'version' ? 'Install it again' : 'Install it', '/link?install')));
      })),
      free.length > 0 && h('div', { class: 'notes', key: 'says' },
        p && h('p', null, `These will be together: ${list(p.peers)}. The order and the settings will be those of ${p.settings_from}.`),
        p && Object.keys(p.changes || {}).length > 0 && h('p', null, `Some names are the same: ${list(Object.entries(p.changes).map(([from, to]) => `${from} becomes ${to}`))}.`),
        p?.away?.length > 0 && h('p', null, `${list(p.away)} ${p.away.length === 1 ? 'does' : 'do'} not join: it was unlinked from another of your machines. Link it afterwards.`),
        h('p', { class: 'note' }, 'They will be able to run jobs and copy code from each other, and only among themselves. It is undone whenever you like.')),
      h('div', { class: 'foot', key: 'foot' }, free.length > 0 ? button(ids.length === 0 ? 'Tick at least one' : `Link ${count(ids.length, 'machine', 'machines')}`, () => ids.length && !s.sending && begin(ids), 'primary', { key: 'link', 'aria-disabled': ids.length ? null : 'true' }) : null, anchor('Install trun on another machine', '/link?install', free.length ? 'plain' : 'primary'), back(free.length ? 'Cancel' : 'Back'))];
  }

  function step(p) {
    const done = p.phase === 'done', bad = p.phase === 'failure';
    const what = done ? `Linked over ${p.network === 'Tailscale' ? 'Tailscale' : 'the local Wi-Fi'}` : bad ? stop(upper(p.detail || 'It has not been linked')) : PHASE[p.phase] || p.phase;
    const [project] = Object.keys(live.snapshot.colours);
    return h('li', { key: p.id }, h('span', null, done ? stroke('good', 20, 'Done') : h('span', { class: bad ? 'bad' : '' }, bad ? stroke('bad', 20, 'It failed') : h('span', { role: 'img', 'aria-label': 'Under way', class: 'square small beats', style: { '--c': project ? color({ project }) : 'var(--p0)' } }))),
      h('span', null, h('span', { class: 't' }, p.name), h('span', { class: bad ? 'bad' : 'faint' }, what), p.notice && h('span', { class: 'faint' }, h('br'), p.notice), p.different && h('span', { class: 'faint' }, h('br'), 'It has another version of trun. It is updated from Machines.')));
  }

  function going(x) {
    const n = x.steps.length, bad = x.steps.filter(p => p.phase === 'failure'), good = x.steps.filter(p => p.phase === 'done');
    const steps = h('ul', { class: 'list progress', key: 'steps', 'aria-live': 'polite' }, x.steps.map(step));
    if (x.active) return [headline(n === 1 ? `Linking ${x.steps[0].name}.` : `Linking ${n} machines.`, 'It usually takes less than a minute.'), wentWrong(s), steps, h('div', { class: 'foot', key: 'foot' }, button('Cancel', () => attempt(() => post('/link/cancel'), s), '', { key: 'cancel' }))];
    const giveUp = () => { s.watching = false; s.chosen = null; s.v = null; look(); repaint(); };
    if (bad.length || x.error || good.length < n) {
      const word = k => ['none', 'one', 'two', 'three', 'four', 'five', 'six'][k] || String(k), no = n - good.length;
      return [headline(good.length ? `${upper(word(good.length))} linked and ${word(no)} not.` : n === 1 ? `${x.steps[0].name} has not been linked.` : 'None has been linked.', good.length ? (good.length === 1 ? 'The one that was already works.' : 'The ones that were already work.') : 'Nothing has been changed.'),
        x.error && h('p', { class: 'bad' }, stop(upper(x.error))), wentWrong(s), steps,
        h('div', { class: 'foot', key: 'foot' }, button('Try again', () => begin(x.steps.filter(p => p.phase !== 'done').map(p => p.id)), 'primary', { key: 'retry' }), button('Choose again', giveUp, 'plain', { key: 'choose' }), good.length > 0 && anchor(no === 1 ? 'Go on without it' : 'Go on without them', '/', 'plain'))];
    }
    const ms = live.snapshot.peers, t = ms.filter(m => m.state !== 'down').reduce((a, m) => a + m.budget, 0);
    return [headline('They now work together.', `${t} cores across your ${ms.length} machines.`), h('ol', { 'aria-label': 'Your machines', class: 'machines', key: 'machines' }, ms.map(m => device(m, via(m, true)))),
      x.steps.some(p => p.notice || p.different) && h('ul', { class: 'list progress', key: 'notices' }, x.steps.filter(p => p.notice || p.different).map(step)),
      h('p', { class: 'note', key: 'note' }, 'Launch the tests as always, from any of them. trun chooses where they run and gives you back the result.'),
      h('div', { class: 'foot', key: 'foot' }, anchor('Choose the order', '/machines', 'primary'), anchor('Go to Now', '/', 'plain'))];
  }

  return {
    title: () => installs ? 'Install on another machine' : 'Link machines',
    cls: 'short',
    closes() { open = false; },
    changes(ev) {
      if (ev === 'connection' && live.connected && !s.v && !s.line) bring();
      if (ev !== 'link.update') return;
      const { active, steps } = live.link;
      if (active) s.watching = true;
      else if (wasGoing) { // it has finished: it is said, and the focus goes to the title
        focusOn();
        announce((steps || []).every(p => p.phase === 'done') ? 'They now work together' : 'Not all of them have been linked');
      }
      wasGoing = active;
    },
    beats() { // the list appears by itself as soon as what was missing is solved
      if (!installs && !s.watching && Date.now() - last > 5000) look();
      return false;
    },
    view() {
      if (installs) return install();
      if (s.watching && live.link?.steps.length) return going(live.link);
      if (!s.v) return [headline('Looking for your machines.', 'The ones in your Tailscale account.'), wentWrong(s), h('div', { class: 'foot' }, back())];
      return s.v.missing ? lacks(s.v.why, s.v.missing) : choose();
    },
  };
}
