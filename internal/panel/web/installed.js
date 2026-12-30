// What a machine has installed for others: how much it takes up, its maximum, when it is cleaned
// and the question of the first time (0007, R-22 and R-25).
import { h, post, button, section, attempt, wentWrong, repaint, decimal, thousands, upper, day, focusOn } from '/base.js';
import { fields } from '/fields.js';
import { notTaking } from '/now.js';

const GB = 2 ** 30;
const size = b => b >= GB ? `${decimal(b / GB).replace('.0', '')} GB` : b > 0 && b < 2 ** 20 ? 'less than 1 MB' : `${Math.round(b / 2 ** 20)} MB`;

export function installed(key) {
  const s = { error: '', lowered: 0 };
  const { place, said, field, setting } = fields(s);
  const answer = (d, yes) => attempt(async () => {
    await post(`/machines/${key}/deps`, { yes, gb: d.max_gb });
    s.lowered = 0;
    focusOn();
  }, s);

  // Until a person answers, nothing is deleted. The first time there is no "No": it goes on
  // waiting, and with a higher maximum it no longer asks.
  function asks(m) {
    const d = m.cleanup?.deps;
    if (!d?.asks || m.state === 'down') return null;
    const low = notTaking(m) === 'Low on disk', first = !d.uses_gb, removal = d.frees > 0 && `${d.up_to ? 'Up to' : 'The'} ${size(d.frees)} unused for longest`;
    const again = 'and installed again when a job needs them.';
    return h('section', { role: 'alertdialog', 'aria-label': 'Confirm', class: 'box raised', key: 'deps' },
      h('div', null, h('h2', null, low ? 'It is low on disk and takes no jobs' : `Keep what is installed under ${d.max_gb} GB?`),
        h('p', { class: 'note' }, [!first && `${s.lowered === d.max_gb ? '' : 'Somebody has asked for it. '}Now the maximum is ${d.uses_gb} GB${low ? `, and ${d.max_gb} GB is asked for` : ''}. `, first && `What was installed here for other machines takes up ${size(d.bytes)}. `,
          removal ? `${removal} would be deleted, ${again}` : 'Nothing would be deleted now.', first && ' Your folders are not touched.', first && !low && ' To keep more, raise the maximum below.'].filter(Boolean).join(''))),
      wentWrong(s),
      h('div', { class: 'actions' }, button(removal ? `Delete ${d.up_to ? 'up to ' : ''}${size(d.frees)}` : 'Keep that maximum', () => answer(d, true), removal ? 'danger' : 'primary'), !first && button('No', () => answer(d, false))));
  }

  const gigas = t => {
    const v = Number(t.replace(',', '.'));
    return t !== '' && Number.isFinite(v) && v > 0 && v <= 10000 ? v : 'Type a number of GB, such as 10. It has not been saved.';
  };
  const save = v => attempt(async () => {
    s.lowered = v;
    await post(`/machines/${key}/deps_max`, { gb: v });
    said('most', 'Saved');
  }, place('most'));

  function part(m) {
    const c = m.cleanup, d = c?.deps;
    if (!d) return null;
    const pct = Math.min(100, d.bytes / (d.max_gb * GB) * 100), down = m.state === 'down';
    const pair = (a, b) => h('li', { class: 'pair', key: a }, h('span', null, a), h('span', null, b));
    const used = e => e.copies > 1 ? ` · ${e.copies} copies` : e.shared ? e.copies ? ' · 1 copy' : ' · no copy' : '';
    const several = d.environments?.length > 1 || d.environments?.[0]?.shared;
    const common = !d.others && d.bytes - (d.environments || []).reduce((n, e) => n + e.bytes, 0) >= 2 ** 20;
    return section('installed', 'Installed for other machines', [
      h('div', { class: 'uses' }, h('div', null, h('span', null, d.bytes ? upper(size(d.bytes)) : 'Nothing'), h('span', { class: 'faint' }, `of ${thousands(d.max_gb)} GB`)), h('div', { class: 'fill', 'aria-hidden': 'true' }, h('i', { style: { width: `${pct}%` } }))),
      !down && setting('most', 'At most', 'Over this, those unused for longest are deleted.', field('most', 'GB', d.max_gb, gigas, save)),
      d.cannot_share && h('p', { class: 'note' }, 'trun cannot share dependencies on this machine: each copy installs its own.'),
      several && common && h('p', { class: 'note' }, 'Each line is what deleting it would free. What several have in common is only in the total.'),
      h('ul', { class: 'list' }, several && d.environments.map((e, i) => h('li', { class: 'pair', key: i }, h('span', null, e.name + used(e)), h('span', null, (e.up_to ? 'up to ' : '') + size(e.bytes)))),
        several && d.others > 0 && pair('Others', String(d.others)),
        pair('Last clean-up', c.last ? day(c.last) : 'Not yet'), !down && c.next && pair('Next one', c.next < Date.now() ? 'In a moment' : day(c.next)))]);
  }
  return { asks, part };
}
