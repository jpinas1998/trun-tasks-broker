// Equipos: a quién se le da cada trabajo (R-12).
import { h, vivo, api, post, enlace, titular, selector, trazo, intentar, dichoMal, repintar, decir, boton } from '/base.js';
import { via } from '/ahora.js';

export function equipos() {
  const s = { error: '', ks: null }; // ks: el orden que se acaba de poner, hasta que llegue
  let guarda = null;
  const ordenar = (ks, dice) => {
    s.ks = ks;
    decir(dice);
    repintar();
    clearTimeout(guarda); // varias flechas seguidas son un solo cambio
    guarda = setTimeout(() => intentar(async () => {
      try { await api('/order', 'PUT', { equipos: ks }); } catch (e) { s.ks = null; throw e; }
    }, s), 250);
  };
  const usar = (m, si) => intentar(() => post(`/machines/${m.clave}/${si ? 'undrain' : 'drain'}`), s);

  return {
    titulo: () => 'Equipos',
    clase: 'media',
    cambia() {
      if (s.ks && vivo.foto && s.ks.join() === vivo.foto.equipos.map(m => m.clave).join()) s.ks = null;
    },
    ver() {
      const f = vivo.foto, orden = f.modo === 'orden', sitio = m => { const i = s.ks ? s.ks.indexOf(m.clave) : -1; return i < 0 ? 99 : i; };
      const ms = s.ks ? [...f.equipos].sort((a, b) => sitio(a) - sitio(b)) : f.equipos;
      const mueve = (i, d) => e => {
        const ks = ms.map(m => m.clave), j = i + d;
        [ks[i], ks[j]] = [ks[j], ks[i]];
        const li = e.currentTarget.closest('li');
        ordenar(ks, `${ms[i].nombre}, el ${j + 1} de ${ms.length}`);
        queueMicrotask(() => { // en un extremo, esa flecha se apaga: el foco pasa a la otra
          const bs = li.querySelectorAll('.mueve button');
          const b = bs[d < 0 ? 0 : 1];
          (b.disabled ? bs[d < 0 ? 1 : 0] : b).focus();
        });
      };
      return [titular('Tus equipos.', ms.length > 1 ? 'Tú eliges quién va primero.' : 'De momento, solo este.', enlace('Vincular equipos', '/vincular', 'principal')), dichoMal(s),
        h('section', { 'aria-label': 'Orden', class: 'orden', key: 'orden' },
          ms.length > 1 && h('div', { class: 'arriba', key: 'modo' }, selector('A quién se le da cada trabajo', [['orden', 'En mi orden'], ['libre', 'Al más libre']], f.modo, modo => intentar(() => api('/order', 'PUT', { modo }), s)),
            h('span', { class: 'seg' }, orden ? 'Cada trabajo va al primero de la lista con sitio.' : 'trun lo mira en cada momento. El orden no cuenta.')),
          h('ol', { class: 'lista', key: 'lista' }, ms.map((m, i) => h('li', { key: m.clave, class: m.usar ? '' : 'apagado' },
            orden && ms.length > 1 && h('span', { class: 'n', key: 'n' }, i + 1),
            h('span', { class: 'q', key: 'q' }, h('a', { href: `/equipos/${m.clave}` }, m.nombre), h('span', null, m.usar ? `${m.presupuesto} ${m.presupuesto === 1 ? 'núcleo' : 'núcleos'} para trun` : 'No recibe trabajos, pero puede mandarlos')),
            h('span', { class: 'via', key: 'via' }, via(m, true)),
            orden && ms.length > 1 && h('span', { class: 'mueve', key: 'mueve' }, boton(trazo('sube'), mueve(i, -1), 'icono', { 'aria-label': `Subir ${m.nombre}`, disabled: i === 0 }), boton(trazo('baja'), mueve(i, 1), 'icono', { 'aria-label': `Bajar ${m.nombre}`, disabled: i === ms.length - 1 })),
            h('label', { class: 'usar', key: 'usar' }, h('span', { 'aria-hidden': 'true' }, 'Usar'), h('input', { type: 'checkbox', role: 'switch', 'aria-label': `Usar ${m.nombre}`, marcado: m.usar, onchange: e => usar(m, e.target.checked) })))))),
        ms.length > 1 && h('div', { class: 'notas', key: 'notas' }, h('p', { class: 'nota' }, 'El orden vale para todos: da igual desde cuál lances el trabajo.'),
          h('p', { class: 'nota' }, 'Lo que dura unos segundos se queda donde lo lanzas, porque mandarlo tardaría más.'),
          h('p', { class: 'nota' }, 'Si a un equipo le falta algo para un proyecto, trun pasa al siguiente.'))];
    },
  };
}
