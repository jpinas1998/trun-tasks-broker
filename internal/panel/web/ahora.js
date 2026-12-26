// Ahora: qué corre, dónde, qué espera y qué queda libre (R-4 a R-7).
import { h, vivo, boton, enlace, titular, seccion, cuadro, trazo, color, quien, queHace, ruta, lleva, cuantos, desde, mayus, equipo, nombreDe, post, intentar, dichoMal, repintar, copiar, lista, cancelar, cancelando, enfoca } from '/base.js';
import { espera as porque } from '/trabajo.js';

// recibe dice si un equipo puede recibir ahora un trabajo; si no, por qué.
export function noRecibe(m) {
  if (m.estado === 'caida') return 'Sin conexión';
  if (m.estado === 'otra_version') return 'Otra versión';
  if (!m.usar) return 'No se usa';
  if (m.no_recibe) return /disco/.test(m.no_recibe) ? 'Poco disco' : mayus(m.no_recibe);
  if (m.frenada) return `CPU al ${m.cpu} %`;
  return '';
}
const usa = m => (m.corren || []).reduce((n, c) => n + c.nucleos, 0);
export const libres = m => noRecibe(m) ? 0 : Math.max(0, m.presupuesto - usa(m));

export function via(m, conMS) {
  if (m.yo) return 'Este equipo';
  if (m.estado === 'caida') return m.desde ? `Sin conexión desde ${desde(m.desde)}` : 'Sin conexión';
  const r = m.red ? mayus(m.red) : 'Conectando';
  return conMS && m.latencia_ms ? `${r}, ${Math.round(m.latencia_ms)} ms` : r;
}

// Una barrita por núcleo: del color del proyecto que lo usa, gris si está libre, un punto si
// es para ti y una raya si ahora no se puede usar.
export function nucleos(m, clase = '') {
  const cae = m.estado === 'caida', dice = [], is = [];
  const pon = (n, c, estilo) => { for (let i = 0; i < n; i++) is.push(h('i', { class: c, estilo })); };
  const total = Math.max(m.nucleos_logicos, m.presupuesto);
  let quedan = total;
  if (cae) pon(total, 'raya');
  if (!cae) for (const c of m.corren || []) {
    const n = Math.min(c.nucleos, quedan);
    quedan -= n;
    pon(n, '', { '--c': color(c) });
    dice.push(`${n} con ${c.repo}`);
  }
  const l = Math.min(libres(m), quedan), tuyos = Math.min(Math.max(0, total - m.presupuesto), quedan - l), no = quedan - l - tuyos;
  if (!cae) {
    pon(l, '');
    pon(no, 'raya');
    pon(tuyos, 'tuyo');
  }
  if (l) dice.push(cuantos(l, 'libre', 'libres'));
  if (no) dice.push(`${no} sin usar`);
  if (tuyos) dice.push(`${tuyos} para ti`);
  return h('div', { role: 'img', 'aria-label': cae ? 'Sin conexión' : `${total} núcleos: ${lista(dice)}`, class: `nucleos ${clase}`, estilo: { '--n': total } }, is);
}

export function aparato(m, sub) {
  const no = !m.yo && m.estado === 'caida' ? '' : noRecibe(m);
  return h('li', { key: m.clave }, nucleos(m), h('div', null, h('a', { href: `/equipos/${m.clave}`, class: 'nombre' + (m.estado === 'caida' && !m.yo ? ' seg' : '') }, m.nombre), h('div', { class: 'bajo' }, sub || via(m) + (no ? `. ${no}` : ''))));
}

export function lanzar() {
  const orden = 'trun npm test';
  return h('section', { 'aria-label': 'Cómo lanzar uno', class: 'seccion', key: 'lanzar' },
    h('p', { class: 'nota' }, 'Pon trun delante de lo que lanzas siempre, en la carpeta de tu proyecto:'),
    h('div', { class: 'linea' }, h('code', { tabindex: '0' }, orden), copiar(orden)));
}

const enCola = t => porque(t.motivo, t.de);

export function donde(t) {
  const n = nombreDe(t.equipo);
  if (t.estado === 'copiando') return `Copiando el código a ${n}`;
  if (t.estado === 'instalando') return `Instalando dependencias en ${n}`;
  return n;
}

const PASOS = [['Entra con la misma cuenta de Tailscale', 'En todos. Así trun sabe que son tuyos y los encuentra solo.'], ['Instala trun en los demás', 'Una línea en su terminal.'], ['Elige cuáles se vinculan', 'Desde cualquiera. Los demás se enteran.']];

export function ahora() {
  const s = { pide: '', error: '' };

  function fila(t, espera) {
    const k = `${t.de}/${t.id}`, pide = s.pide === k, id = 'quita-' + k;
    const t0 = !espera && t.inicio ? t.inicio : t.encolado;
    return h('li', { class: 'fila', key: k },
      h('span', { class: 'que', title: t.comando }, cuadro(color(t), espera ? 'hueco' : ''), h('span', null, h('a', { href: ruta(t) }, quien(t)), ' ', h('span', { class: 'seg' }, queHace(t)))),
      h('span', { class: 'donde' }, espera ? enCola(t) : donde(t)),
      h('span', { class: 'tiempo' }, lleva(Date.now() - new Date(t0))),
      h('span', { class: 'quitar' }, cancelando(t.de, t.id) ? h('span', { class: 'seg' }, 'Cancelando…') : pide
        ? [boton('Cancelar', () => { s.pide = ''; cancelar(t.de, t.id, s); }, 'peligro', { key: 'si', 'aria-label': `Cancelar ${quien(t)}, sí`, alCrear: el => queueMicrotask(() => el.focus()) }), boton('No', () => { s.pide = ''; enfoca(id); repintar(); }, '', { key: 'no' })]
        : boton(trazo('mal', 18), () => { s.pide = k; repintar(); }, 'icono', { key: 'pide', id, 'aria-label': `Cancelar ${quien(t)} ${queHace(t)}` })));
  }

  const sola = () => vivo.foto.equipos.length < 2 && !vivo.foto.trabajos.length && !vivo.foto.pausada;
  return {
    get clase() { return sola() ? 'corta' : ''; },
    titulo: () => {
      const n = vivo.foto.trabajos.filter(t => t.estado !== 'en_cola').length;
      return n ? `(${n}) Ahora` : 'Ahora';
    },
    late: () => vivo.foto?.trabajos.length > 0,
    ver() {
      const f = vivo.foto, corren = f.trabajos.filter(t => t.estado !== 'en_cola'), esperan = f.trabajos.filter(t => t.estado === 'en_cola');
      const quedan = f.equipos.reduce((n, m) => n + libres(m), 0), solo = f.equipos.length < 2, nada = !f.trabajos.length;
      const pausar = boton(f.pausada ? 'Reanudar' : 'Pausar', () => intentar(() => post(`/queue/${f.pausada ? 'resume' : 'pause'}`), s), f.pausada ? 'principal' : '', { key: 'pausa' });
      if (sola()) return primera(s);
      const hay = cuantos(corren.length, 'trabajo en marcha.', 'trabajos en marcha.'), en = esperan.length === 1 ? 'Espera 1 trabajo.' : `Esperan ${esperan.length} trabajos.`;
      let arriba, abajo;
      if (f.pausada) [arriba, abajo] = corren.length ? [hay, 'La cola está en pausa.' + (esperan.length ? ' ' + en : '')] : ['La cola está en pausa.', esperan.length ? en : 'No entra ningún trabajo.'];
      else if (nada) [arriba, abajo] = ['Todo libre.', quedan ? `${cuantos(quedan, 'núcleo', 'núcleos')} esperando trabajo.` : 'Ahora mismo ningún equipo recibe trabajos.'];
      else [arriba, abajo] = [corren.length ? hay : 'Nada en marcha.', quedan ? (quedan === 1 ? 'Queda 1 núcleo libre.' : `Quedan ${quedan} núcleos libres.`) : 'No queda ningún núcleo libre.'];
      return [titular(arriba, abajo, pausar), dichoMal(s),
        h('ol', { 'aria-label': f.modo === 'orden' ? 'Tus equipos, en tu orden' : 'Tus equipos', class: 'equipos', key: 'equipos' }, f.equipos.map(m => aparato(m))),
        corren.length > 0 && seccion('em', 'En marcha', h('ul', { class: 'lista' }, corren.map(t => fila(t, false)))),
        esperan.length > 0 && seccion('ec', 'En cola', h('ul', { class: 'lista' }, esperan.map(t => fila(t, true)))),
        nada && lanzar(),
        solo && h('div', { class: 'pie', key: 'invita' }, enlace('Vincular equipos', '/vincular'), h('span', { class: 'seg' }, 'Con otro equipo, trun reparte el trabajo entre los dos.'))];
    },
  };
}

function primera(s) {
  const yo = equipo(vivo.foto.yo);
  return [titular('Vincula tus equipos.', 'Da igual el sistema que lleven.'), dichoMal(s),
    h('ol', { class: 'lista pasos', key: 'pasos' }, PASOS.map(([a, b], i) => h('li', null, h('span', null, i + 1), h('span', null, h('span', { class: 'fuerte' }, a), h('span', { class: 'seg' }, b))))),
    h('div', { class: 'pie', key: 'pie' }, enlace('Elegir equipos', '/vincular', 'principal'), enlace('Instalar trun en otro equipo', '/vincular?instalar', 'texto')),
    seccion('mientras', 'Mientras tanto, en este', [h('ol', { 'aria-label': 'Este equipo', class: 'equipos' }, yo && aparato(yo, libres(yo) ? `Todo libre. ${cuantos(libres(yo), 'núcleo', 'núcleos')} esperando trabajo` : noRecibe(yo))), lanzar()])];
}
