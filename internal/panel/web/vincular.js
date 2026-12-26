// Vincular: elegir, un solo «sí», y cómo va cada equipo (R-14).
import { h, vivo, api, post, boton, enlace, titular, trazo, copiar, intentar, dichoMal, repintar, lista, mayus, punto, color, conOrdenes, decir, enfoca } from '/base.js';
import { aparato, via } from '/ahora.js';

const SITUACION = { // las mismas palabras que `trun link`
  wifi: 'En tu misma wifi', tailscale: 'Por Tailscale', sin_trun: 'Todavía no tiene trun', apagado: 'Apagado', vinculado: 'Ya vinculado',
  sin_respuesta: 'No contesta: mira su cortafuegos', version: 'Su trun es demasiado viejo', cerrado: 'No acepta: hay que vincularlo desde él',
};
const FASE = { conectando: 'Conectando', vinculando: 'Vinculando', probando: 'Probando la conexión', espera: 'Acéptalo en ese equipo, porque no se instaló desde este' };
const FALTA = {
  instalar: ['Falta Tailscale en este equipo.', ['Instala Tailscale.', 'Entra con la misma cuenta que en los demás.', 'Vuelve aquí: la lista aparece sola.'], ['Descargar Tailscale', 'https://tailscale.com/download']],
  sesion: ['Falta entrar en Tailscale.', ['Abre Tailscale en este equipo, o ejecuta `tailscale up`.', 'Entra con la misma cuenta que en los demás.', 'Vuelve aquí: la lista aparece sola.']],
  aprobar: ['Falta aprobar este equipo.', ['Entra en la consola de Tailscale, con tu cuenta.', 'Aprueba este equipo en la lista.', 'Vuelve aquí: la lista aparece sola.'], ['Abrir la consola de Tailscale', 'https://login.tailscale.com/admin/machines']],
  arrancar: ['Tailscale está parado en este equipo.', ['Ábrelo, o ejecuta `tailscale up`.', 'Vuelve aquí: la lista aparece sola.']],
};

export function vincular() {
  const s = { error: '', v: null, elige: null, previo: null, mirando: !!vivo.vinculo?.va, linea: '', manda: false };
  const instala = new URLSearchParams(location.search).has('instalar');
  let abierto = true, ultimo = 0, buscando = false, iba = s.mirando;

  async function buscar() {
    if (buscando || instala) return;
    buscando = true;
    try {
      const v = await api('/link');
      if (!abierto) return;
      s.v = v;
      s.error = '';
      const libres = v.equipos.filter(sePuede);
      if (s.elige === null && libres.length) s.elige = new Set(libres.map(e => e.id));
      if (v.progreso.va) s.mirando = true;
      prever();
    } catch (e) { if (!s.v) s.error = punto(mayus(e.message)); }
    ultimo = Date.now();
    buscando = false;
    repintar();
  }
  const sePuede = e => e.estado === 'wifi' || e.estado === 'tailscale';
  const elegidos = () => (s.v?.equipos || []).filter(e => sePuede(e) && s.elige?.has(e.id)).map(e => e.id);

  // Lo que va a pasar se enseña antes del «sí» (0002, R-8 y R-9).
  async function prever() {
    const ids = elegidos();
    s.previo = null;
    if (ids.length) {
      const p = await post('/link/preview', { ids }).catch(() => null);
      if (abierto && ids.join() === elegidos().join()) s.previo = p;
    }
    repintar();
  }
  const marcar = (e, si) => { s.elige ||= new Set(); si ? s.elige.add(e.id) : s.elige.delete(e.id); prever(); repintar(); };
  const empezar = ids => intentar(async () => {
    s.manda = true;
    try {
      await post('/link/start', { ids }); // cómo va lo cuenta la conexión, en orden
    } finally { s.manda = false; }
  }, s);

  const linea = () => api('/install').then(x => { s.linea = x.linea; s.error = ''; }).catch(e => { s.error = punto(mayus(e.message)); }).finally(repintar);
  const traer = instala ? linea : buscar;
  traer();

  const atras = (t = 'Cancelar') => enlace(t, vivo.foto.equipos.length > 1 ? '/equipos' : '/', 'texto');

  function instalar() {
    return [titular('Instala trun en el otro equipo.', 'Pega una línea en su terminal.'), dichoMal(s),
      h('section', { class: 'seccion', key: 'linea' }, h('div', null, h('h2', { class: 'menor' }, 'Mac o Linux'), h('p', { class: 'nota' }, 'En la app Terminal.')), s.linea ? h('div', { class: 'linea' }, h('code', { tabindex: '0' }, s.linea), copiar(s.linea)) : !s.error && h('p', { class: 'nota' }, 'Preparándola…')),
      h('section', { key: 'win' }, h('h2', { class: 'menor' }, 'Windows'), h('p', { class: 'nota' }, 'Llega después de Mac y Linux.')),
      h('p', { class: 'nota', key: 'nota' }, 'Se la da este equipo, sin pasar por ninguna web. No pide permisos de administrador. Necesita Tailscale con tu cuenta.'),
      h('div', { class: 'pie', key: 'pie' }, enlace('Ya está', '/vincular', 'principal'), enlace('Cancelar', '/vincular', 'texto'))];
  }

  function falta(por, texto) {
    const [t, pasos, e] = FALTA[por] || [punto(texto), ['Resuélvelo y vuelve aquí: la lista aparece sola.']];
    return [titular(t, 'trun encuentra tus equipos con él.'), h('ol', { class: 'numerada', key: 'pasos' }, pasos.map(p => h('li', null, conOrdenes(p)))),
      h('div', { class: 'pie', key: 'pie' }, e && enlace(e[0], e[1], 'principal', { target: '_blank', rel: 'noreferrer' }), atras())];
  }

  function elegir() {
    const es = s.v.equipos, ids = elegidos(), libres = es.filter(sePuede), p = s.previo;
    const orden = { wifi: 0, tailscale: 0, sin_trun: 1, version: 1, cerrado: 2, sin_respuesta: 2, apagado: 3, vinculado: 4 };
    if (!es.length) return [titular('Solo se ve este equipo.', 'Es el único de tu cuenta de Tailscale.'), h('p', { class: 'nota' }, 'Entra con la misma cuenta en los demás e instala trun en ellos. Aparecerán aquí solos.'), h('div', { class: 'pie' }, enlace('Instalar trun en otro equipo', '/vincular?instalar', 'principal'), atras('Volver'))];
    return [titular(libres.length ? '¿Qué equipos vinculamos?' : 'Ahora no hay ninguno que vincular.', libres.length ? 'Estos son los de tu cuenta.' : 'Los nuevos salen aquí solos.'), dichoMal(s),
      h('ul', { class: 'lista elige', key: 'lista' }, [...es].sort((a, b) => orden[a.estado] - orden[b.estado] || a.nombre.localeCompare(b.nombre)).map(e => {
        const win = e.sistema === 'windows' && e.estado === 'sin_trun';
        const sub = win ? 'Windows llega después' : SITUACION[e.estado] + (e.con?.length && sePuede(e) ? `, con ${lista(e.con)}` : '');
        const que = h('span', null, h('span', { class: 't' }, e.nombre), h('span', { class: 'seg' }, sub));
        if (sePuede(e)) return h('li', { key: e.id }, h('label', null, h('input', { type: 'checkbox', marcado: s.elige?.has(e.id), onchange: x => marcar(e, x.target.checked) }), que));
        return h('li', { key: e.id }, h('div', { class: 'no' }, que, !win && (e.estado === 'sin_trun' || e.estado === 'version') && enlace(e.estado === 'version' ? 'Instalarlo otra vez' : 'Instalarlo', '/vincular?instalar')));
      })),
      libres.length > 0 && h('div', { class: 'notas', key: 'dice' },
        p && h('p', null, `Quedarán juntos ${lista(p.equipos)}. El orden y los ajustes serán los de ${p.ajustes_de}.`),
        p && Object.keys(p.cambios || {}).length > 0 && h('p', null, `Hay nombres iguales: ${lista(Object.entries(p.cambios).map(([de, a]) => `${de} pasa a llamarse ${a}`))}.`),
        p?.fuera?.length > 0 && h('p', null, `${lista(p.fuera)} no ${p.fuera.length === 1 ? 'entra' : 'entran'}: se desvinculó desde otro de tus equipos. Vincúlalo después.`),
        h('p', { class: 'nota' }, 'Podrán ejecutar trabajos y copiarse el código unos de otros, y solo entre ellos. Se deshace cuando quieras.')),
      h('div', { class: 'pie', key: 'pie' }, libres.length > 0 ? boton(ids.length === 0 ? 'Marca al menos uno' : ids.length === 1 ? 'Vincular 1 equipo' : `Vincular ${ids.length} equipos`, () => ids.length && !s.manda && empezar(ids), 'principal', { key: 'vincula', 'aria-disabled': ids.length ? null : 'true' }) : null, enlace('Instalar trun en otro equipo', '/vincular?instalar', libres.length ? 'texto' : 'principal'), atras(libres.length ? 'Cancelar' : 'Volver'))];
  }

  function paso(p) {
    const hecho = p.fase === 'hecho', mal = p.fase === 'fallo';
    const que = hecho ? `Vinculado por ${p.red === 'Tailscale' ? 'Tailscale' : 'la wifi local'}` : mal ? punto(mayus(p.detalle || 'No se ha vinculado')) : FASE[p.fase] || p.fase;
    const yo = vivo.foto.colores;
    return h('li', { key: p.id }, h('span', null, hecho ? trazo('bien', 20, 'Hecho') : h('span', { class: mal ? 'mal' : '' }, mal ? trazo('mal', 20, 'Falló') : h('span', { role: 'img', 'aria-label': 'En ello', class: 'cuadro chico late', estilo: { '--c': Object.keys(yo).length ? color({ proyecto: Object.keys(yo)[0] }) : 'var(--p0)' } }))),
      h('span', null, h('span', { class: 't' }, p.nombre), h('span', { class: mal ? 'mal' : 'seg' }, que), p.aviso && h('span', { class: 'seg' }, h('br'), p.aviso), p.distinta && h('span', { class: 'seg' }, h('br'), 'Lleva otra versión de trun. Se actualiza desde Equipos.')));
  }

  function va(x) {
    const n = x.pasos.length, mal = x.pasos.filter(p => p.fase === 'fallo'), bien = x.pasos.filter(p => p.fase === 'hecho');
    const pasos = h('ul', { class: 'lista progreso', key: 'pasos', 'aria-live': 'polite' }, x.pasos.map(paso));
    if (x.va) return [titular(n === 1 ? `Vinculando ${x.pasos[0].nombre}.` : `Vinculando ${n} equipos.`, 'Suele tardar menos de un minuto.'), dichoMal(s), pasos, h('div', { class: 'pie', key: 'pie' }, boton('Cancelar', () => intentar(() => post('/link/cancel'), s), '', { key: 'cancela' }))];
    const dejar = () => { s.mirando = false; s.elige = null; s.v = null; buscar(); repintar(); };
    if (mal.length || x.error || bien.length < n) {
      const num = k => ['ninguno', 'uno', 'dos', 'tres', 'cuatro', 'cinco', 'seis'][k] || String(k), no = n - bien.length;
      return [titular(bien.length ? `${mayus(num(bien.length))} ${bien.length === 1 ? 'vinculado' : 'vinculados'} y ${num(no)} no.` : n === 1 ? `${x.pasos[0].nombre} no se ha vinculado.` : 'No se ha vinculado ninguno.', bien.length ? (bien.length === 1 ? 'El que sí, ya funciona.' : 'Los que sí, ya funcionan.') : 'No se ha cambiado nada.'),
        x.error && h('p', { class: 'mal' }, punto(mayus(x.error))), dichoMal(s), pasos,
        h('div', { class: 'pie', key: 'pie' }, boton('Volver a intentarlo', () => empezar(x.pasos.filter(p => p.fase !== 'hecho').map(p => p.id)), 'principal', { key: 'reintenta' }), boton('Elegir otra vez', dejar, 'texto', { key: 'elige' }), bien.length > 0 && enlace(no === 1 ? 'Seguir sin él' : 'Seguir sin ellos', '/', 'texto'))];
    }
    const ms = vivo.foto.equipos, t = ms.filter(m => m.estado !== 'caida').reduce((a, m) => a + m.presupuesto, 0);
    return [titular('Ya trabajan juntos.', `${t} núcleos entre tus ${ms.length} equipos.`), h('ol', { 'aria-label': 'Tus equipos', class: 'equipos', key: 'equipos' }, ms.map(m => aparato(m, via(m, true)))),
      x.pasos.some(p => p.aviso || p.distinta) && h('ul', { class: 'lista progreso', key: 'avisos' }, x.pasos.filter(p => p.aviso || p.distinta).map(paso)),
      h('p', { class: 'nota', key: 'nota' }, 'Lanza los tests como siempre, desde cualquiera. trun elige dónde corren y te devuelve el resultado.'),
      h('div', { class: 'pie', key: 'pie' }, enlace('Elegir el orden', '/equipos', 'principal'), enlace('Ir a Ahora', '/', 'texto'))];
  }

  return {
    titulo: () => instala ? 'Instalar en otro equipo' : 'Vincular equipos',
    clase: 'corta',
    cierra() { abierto = false; },
    cambia(ev) {
      if (ev === 'conexion' && vivo.conecta && !s.v && !s.linea) traer();
      if (ev !== 'link.update') return;
      const { va, pasos } = vivo.vinculo;
      if (va) s.mirando = true;
      else if (iba) { // ha terminado: se dice, y el foco va al título
        enfoca();
        decir((pasos || []).every(p => p.fase === 'hecho') ? 'Ya trabajan juntos' : 'No se han vinculado todos');
      }
      iba = va;
    },
    late() { // la lista aparece sola en cuanto se arregla lo que faltaba
      if (!instala && !s.mirando && Date.now() - ultimo > 5000) buscar();
      return false;
    },
    ver() {
      if (instala) return instalar();
      if (s.mirando && vivo.vinculo?.pasos.length) return va(vivo.vinculo);
      if (!s.v) return [titular('Buscando tus equipos.', 'Son los de tu cuenta de Tailscale.'), dichoMal(s), h('div', { class: 'pie' }, atras())];
      return s.v.falta ? falta(s.v.por, s.v.falta) : elegir();
    },
  };
}
