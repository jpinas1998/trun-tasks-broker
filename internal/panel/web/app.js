// Arranca el panel: la sesión, la conexión, las direcciones y lo que rodea a cada pantalla.
import { h, pintar, boton, enlace, titular, trazo, T, llave, siPierde, post, vivo, alRepintar, color, copiar, equipo, dichoMal, intentar, ir, enfoca } from '/base.js';
import { Conexion } from '/conexion.js';
import { ahora } from '/ahora.js';
import { historial } from '/historial.js';
import { trabajo } from '/trabajo.js';
import { equipos } from '/equipos.js';
import { equipo as unEquipo } from '/equipo.js';
import { ajustes } from '/ajustes.js';
import { vincular } from '/vincular.js';

const RUTAS = [
  [/^\/$/, ahora, 'Ahora'],
  [/^\/historial$/, historial, 'Historial'],
  [/^\/trabajos\/([^/]+)\/(\d+)$/, trabajo, 'Ahora'],
  [/^\/equipos$/, equipos, 'Equipos'],
  [/^\/equipos\/([^/]+)$/, unEquipo, 'Equipos'],
  [/^\/ajustes$/, ajustes, 'Ajustes'],
  [/^\/vincular$/, vincular, 'Equipos'],
];
const SECCIONES = [['Ahora', '/'], ['Historial', '/historial'], ['Equipos', '/equipos'], ['Ajustes', '/ajustes']];

let pantalla = null, seccion = '', entrado = false, porque = '';
const version = document.documentElement.dataset.version;

// --- La conexión -----------------------------------------------------------------------------

let mandar = () => {};
const oyen = new Map(); // salidas en directo de esta pestaña
let siguiente = 0;

function recibir(evento, dato) {
  if (evento === 'estado') {
    vivo.foto = dato;
    if (dato.version !== version) return renovar(dato.version);
  } else if (evento === 'link.update') vivo.vinculo = dato;
  else if (evento === 'conexion') {
    vivo.conecta = dato.si;
    if (dato.motivo === 'sin_sesion') return fuera();
    if (dato.si) for (const f of oyen.values()) f({ falla: true }); // lo de antes se cortó: que se vuelva a pedir
  } else if (evento === 'job.output') return oyen.get(dato.n)?.(dato);
  else return pantalla?.pasa?.(evento, dato);
  pantalla?.cambia?.(evento);
  render();
}

// renovar: trun se ha actualizado, y esta página es de la versión anterior.
function renovar(v) {
  try {
    if (sessionStorage.getItem('trun.version') === v) return render();
    sessionStorage.setItem('trun.version', v);
  } catch { return render(); }
  location.reload();
}

function conectar() {
  if (window.SharedWorker) {
    const w = new SharedWorker(`/trabajador.js?v=${encodeURIComponent(version)}`, { type: 'module', name: 'trun ' + version });
    w.port.onmessage = ({ data: m }) => recibir(m.evento, m.dato);
    w.port.start();
    mandar = m => w.port.postMessage(m);
    w.onerror = solo; // no se ha podido cargar
    addEventListener('pagehide', () => mandar({ adios: true }));
    addEventListener('pageshow', e => e.persisted && entrado && mandar({ llave: llave.get() }));
  } else solo();
}

function solo() {
  const c = new Conexion(recibir);
  mandar = m => {
    if (m.llave) c.abrir(m.llave);
    if (m.sigue) c.pedir('follow', m.sigue).then(bien => bien || recibir('job.output', { n: m.sigue.n, falla: true }));
    if (m.deja) c.pedir('unfollow', { n: m.deja });
    if (m.adios) c.cerrar();
  };
  if (entrado) mandar({ llave: llave.get() });
}

// escuchar sigue la salida de un trabajo en marcha. Devuelve cómo dejarlo.
export function escuchar(clave, id, desde, f) {
  const n = `${Math.random().toString(36).slice(2)}.${++siguiente}`;
  oyen.set(n, f);
  mandar({ sigue: { n, equipo: clave, id, desde } });
  return () => { if (oyen.delete(n)) mandar({ deja: n }); };
}

// --- La sesión -------------------------------------------------------------------------------

async function entrar() {
  const m = /^#c=(\w+)$/.exec(location.hash);
  if (m) {
    history.replaceState(null, '', location.pathname + location.search); // que no quede en el historial
    try {
      llave.set((await post('/session', { codigo: m[1] })).llave);
    } catch (e) {
      if (!llave.get()) porque = e.estado === 401 ? 'Ese enlace ya se usó o ha caducado.' : e.message;
    }
  }
  if (!llave.get()) return fuera();
  entrado = true;
  mandar({ llave: llave.get() });
  ruta();
}

function fuera() {
  entrado = false;
  llave.set(null);
  mandar({ adios: true });
  vivo.foto = null;
  pantalla?.cierra?.();
  pantalla = null;
  render();
}
siPierde(fuera);
addEventListener('storage', e => { // entrar o salir en una pestaña vale para todas
  if (e.key !== 'trun.llave' && e.key !== null) return;
  if (!llave.get()) fuera();
  else if (!entrado) entrar();
});

// --- Las direcciones -------------------------------------------------------------------------

let altura = null; // a la que se deja la página al pintar

function ruta({ foco = false, y = null } = {}) {
  pantalla?.cierra?.();
  pantalla = null;
  for (const [r, crear, s] of RUTAS) {
    const m = r.exec(location.pathname);
    if (!m) continue;
    seccion = s;
    pantalla = crear(...m.slice(1).map(decodeURIComponent));
    break;
  }
  pantalla ||= nada;
  avisos.error = '';
  altura = y;
  if (foco) enfoca();
  render();
}
const nada = { ver: () => [titular('Aquí no hay nada.', 'Esa dirección no existe.'), h('div', { class: 'pie' }, enlace('Ir a Ahora', '/', 'principal'))], titulo: () => 'No existe', clase: 'corta' };

// «Atrás» deja la pantalla como estaba, también su altura.
history.scrollRestoration = 'manual';
addEventListener('popstate', e => {
  if (!entrado) return;
  vivo.vuelve = true;
  ruta({ foco: true, y: e.state?.y || 0 });
  vivo.vuelve = false;
});
addEventListener('ir', ({ detail: { a, cambia } }) => {
  if (a === location.pathname + location.search) return;
  if (!cambia) history.replaceState({ y: scrollY }, '');
  history[cambia ? 'replaceState' : 'pushState'](null, '', a);
  ruta({ foco: true, y: 0 });
});
document.addEventListener('click', e => {
  const a = e.target.closest?.('a[href]');
  if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || a.target || a.origin !== location.origin || a.hasAttribute('download') || a.getAttribute('href').startsWith('#')) return;
  e.preventDefault();
  ir(a.pathname + a.search);
});

// --- Lo que rodea ----------------------------------------------------------------------------

// La pieza del logo: del color del proyecto que empezó el último (R-20).
function pieza() {
  if (entrado && !vivo.conecta && vivo.foto) return 'var(--rojo)';
  const ts = (vivo.foto?.trabajos || []).filter(t => t.estado !== 'en_cola').sort((a, b) => (a.inicio || a.encolado) < (b.inicio || b.encolado) ? 1 : -1);
  return ts.length ? color(ts[0]) : 'var(--borde)';
}

const cabecera = () => h('header', { class: 'cabecera' },
  h('a', { href: '/', class: 'marca', 'aria-label': 'trun, ir a Ahora' }, h('span', { class: 'palabra', 'aria-hidden': 'true' },
    h('svg', { width: 28, height: 28, viewBox: '0 0 32 32' }, h('path', { d: T, fill: 'currentColor' }), h('rect', { x: 19.5, y: 7, width: 8, height: 8, rx: 1.9, estilo: { fill: pieza() } })), h('span', null, 'run'))),
  h('nav', { 'aria-label': 'Secciones', class: 'secciones' }, SECCIONES.map(([t, a]) => h('a', { href: a, key: t, 'aria-current': seccion === t && entrado ? (location.pathname === a ? 'page' : 'true') : null }, t))));

let dibujado = '';
function icono() {
  const claro = !matchMedia('(prefers-color-scheme: dark)').matches, e = getComputedStyle(document.documentElement);
  const v = pieza(), c = e.getPropertyValue(v.slice(4, -1)).trim();
  const d = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><path d="${T}" fill="${claro ? '#17171A' : '#F4F4F2'}"/><rect x="19.5" y="7" width="8" height="8" rx="1.9" fill="${c}"/></svg>`;
  if (d !== dibujado) document.getElementById('icono').href = 'data:image/svg+xml,' + encodeURIComponent(dibujado = d);
}

// Los avisos salen de uno en uno, el más grave primero (R-18).
const avisos = { error: '' };
function franja() {
  if (!vivo.conecta && (vivo.foto || perdida)) return aviso({ texto: 'No hay conexión con trun', detalle: 'Puede estar arrancando. Se vuelve a intentar cada 2 segundos.' }, [], true);
  const as = (vivo.foto?.avisos || []).filter(a => a.tipo !== 'config' || location.pathname !== '/ajustes'), a = as[0]; // Ajustes ya lo dice
  if (!a) return null;
  const hacer = f => () => intentar(f, avisos);
  const cerrar = hacer(() => post(`/notices/${encodeURIComponent(a.id)}/close`));
  const que = {
    vinculado: () => [boton('No he sido yo', hacer(() => post('/link/undo', { id: a.union })))],
    solicitud: () => [boton('Aceptar', hacer(() => post('/link/answer', { id: a.id, si: true }))), boton('No', hacer(() => post('/link/answer', { id: a.id, si: false })))],
    caida: () => [a.trabajo ? enlace('Ver el trabajo', '/trabajos/' + a.trabajo) : enlace('Ver el historial', '/historial')],
    version: () => [!equipo(a.equipo)?.actualizando && boton('Actualizarlo', hacer(() => post(`/machines/${a.equipo}/update`)))],
    nadie: () => [enlace('Ver equipos', '/equipos')],
    tailscale: () => [enlace('Ver el equipo', '/equipos/' + a.equipo)],
    sesion: () => [a.orden && copiar(a.orden, 'Copiar la orden')],
    config: () => [enlace('Ver Ajustes', '/ajustes')],
  }[a.tipo]?.() || [];
  const quedan = as.length - 1;
  return aviso(a, [quedan > 0 && h('span', { class: 'quedan' }, quedan === 1 ? 'Queda 1' : `Quedan ${quedan}`), ...que,
    boton(trazo('mal', 18), cerrar, 'icono', { 'aria-label': 'Cerrar el aviso' })]);
}

function aviso(a, hace, mal) {
  return h('div', { class: 'franja', key: 'franja' }, h('section', { role: 'status', class: 'aviso sobre', key: a.id || 'red' },
    h('span', { class: 'dice' }, h('span', { class: mal ? 'mal' : '' }, trazo(mal ? 'mal' : 'aviso')), h('span', null, h('b', null, a.texto), h('span', { class: 'seg' }, a.detalle), dichoMal(avisos))),
    hace.length > 0 && h('span', { class: 'hace' }, hace)));
}

const sinLlave = () => h('main', { id: 'contenido', class: 'corta' }, titular('Abre el panel desde trun.', 'Así solo lo ve quien usa este equipo.'),
  porque && h('p', { class: 'seg' }, porque),
  h('div', { class: 'linea' }, h('code', { tabindex: '0' }, 'trun panel'), copiar('trun panel')));

const cargando = () => h('main', { id: 'contenido', key: 'cargando', 'aria-busy': 'true' }, perdida && titular('trun no responde.', 'Puede estar arrancando.'));

let perdida = false;
setTimeout(() => { perdida = true; render(); }, 1500);

let pendiente = false;
function render() {
  if (pendiente) return;
  pendiente = true;
  queueMicrotask(() => { pendiente = false; dibujar(); });
}
alRepintar(render);

function dibujar() {
  const raiz = document.getElementById('raiz');
  if (!entrado) {
    document.title = 'trun';
    seccion = '';
    pintar(raiz, cabecera(), sinLlave());
    return icono();
  }
  const hay = vivo.foto && pantalla;
  pintar(raiz, cabecera(), franja(), hay ? h('main', { id: 'contenido', class: pantalla.clase || '', key: location.pathname }, pantalla.ver()) : cargando());
  if (hay) {
    if (altura !== null) scrollTo(0, altura);
    altura = null;
    document.title = `${pantalla.titulo()} · trun`;
    pantalla.pintada?.();
  }
  icono();
}

setInterval(() => document.visibilityState === 'visible' && entrado && pantalla?.late?.() && render(), 1000);
document.addEventListener('visibilitychange', render);
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', render);

conectar();
entrar();
