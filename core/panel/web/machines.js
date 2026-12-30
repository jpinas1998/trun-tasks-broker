// Machines: which one each job is given to (R-12).
import { h, live, api, post, link, headline, selector, stroke, attempt, wentWrong, repaint, announce, button, count } from '/base.js';
import { via } from '/now.js';

export function machines() {
  const s = { error: '', ks: null }; // ks: the order that has just been set, until it arrives
  let saving = null;
  const sort = (ks, says) => {
    s.ks = ks;
    announce(says);
    repaint();
    clearTimeout(saving); // several arrows in a row are a single change
    saving = setTimeout(() => attempt(async () => {
      try { await api('/order', 'PUT', { peers: ks }); } catch (e) { s.ks = null; throw e; }
    }, s), 250);
  };
  const use = (m, yes) => attempt(() => post(`/machines/${m.key}/${yes ? 'undrain' : 'drain'}`), s);

  return {
    title: () => 'Machines',
    cls: 'medium',
    changes() {
      if (s.ks && live.snapshot && s.ks.join() === live.snapshot.peers.map(m => m.key).join()) s.ks = null;
    },
    view() {
      const f = live.snapshot, ordered = f.mode === 'order', place = m => { const i = s.ks ? s.ks.indexOf(m.key) : -1; return i < 0 ? 99 : i; };
      const ms = s.ks ? [...f.peers].sort((a, b) => place(a) - place(b)) : f.peers;
      const moves = (i, d) => e => {
        const ks = ms.map(m => m.key), j = i + d;
        [ks[i], ks[j]] = [ks[j], ks[i]];
        const li = e.currentTarget.closest('li');
        sort(ks, `${ms[i].name}, number ${j + 1} of ${ms.length}`);
        queueMicrotask(() => { // at one end, that arrow is switched off: the focus goes to the other one
          const bs = li.querySelectorAll('.moves button');
          const b = bs[d < 0 ? 0 : 1];
          (b.disabled ? bs[d < 0 ? 1 : 0] : b).focus();
        });
      };
      return [headline('Your machines.', ms.length > 1 ? 'You choose which one goes first.' : 'For now, only this one.', link('Link machines', '/link', 'primary')), wentWrong(s),
        h('section', { 'aria-label': 'Order', class: 'order', key: 'order' },
          ms.length > 1 && h('div', { class: 'top', key: 'mode' }, selector('Which one each job is given to', [['order', 'In my order'], ['freest', 'To the most idle one']], f.mode, mode => attempt(() => api('/order', 'PUT', { mode }), s)),
            h('span', { class: 'faint' }, ordered ? 'Each job goes to the first one on the list with room.' : 'trun looks at it each time. The order does not count.')),
          h('ol', { class: 'list', key: 'list' }, ms.map((m, i) => h('li', { key: m.key, class: m.use ? '' : 'off' },
            ordered && ms.length > 1 && h('span', { class: 'n', key: 'n' }, i + 1),
            h('span', { class: 'q', key: 'q' }, h('a', { href: `/machines/${m.key}` }, m.name), h('span', null, m.use ? `${count(m.budget, 'core', 'cores')} for trun` : 'It takes no jobs, but it can send them')),
            h('span', { class: 'via', key: 'via' }, via(m, true)),
            ordered && ms.length > 1 && h('span', { class: 'moves', key: 'moves' }, button(stroke('up'), moves(i, -1), 'icon', { 'aria-label': `Move ${m.name} up`, disabled: i === 0 }), button(stroke('down'), moves(i, 1), 'icon', { 'aria-label': `Move ${m.name} down`, disabled: i === ms.length - 1 })),
            h('label', { class: 'use', key: 'use' }, h('span', { 'aria-hidden': 'true' }, 'Use'), h('input', { type: 'checkbox', role: 'switch', 'aria-label': `Use ${m.name}`, checked: m.use, onchange: e => use(m, e.target.checked) })))))),
        ms.length > 1 && h('div', { class: 'notes', key: 'notes' }, h('p', { class: 'note' }, 'The order holds for all of them: it does not matter which one you launch the job from.'),
          h('p', { class: 'note' }, 'What takes a few seconds stays where you launch it, because sending it would take longer.'),
          h('p', { class: 'note' }, 'If a machine lacks something for a project, trun goes on to the next one.'))];
    },
  };
}
