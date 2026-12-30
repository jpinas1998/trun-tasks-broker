// The row of a setting, on any screen: its field, and what happens with it.
import { h, announce, repaint } from '/base.js';

export function fields(s) {
  Object.assign(s, { saved: null, value: {}, bad: {}, sent: {}, place: {} });
  let clears = null;

  // What happens with a setting is said in its row, which is where one is looking.
  const place = id => s.place[id] ||= { error: '' };
  const said = (id, t) => {
    s.saved = { id, t };
    announce(t);
    clearTimeout(clears);
    clears = setTimeout(() => { s.saved = null; repaint(); }, 4000);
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

  return { place, said, field, setting };
}
