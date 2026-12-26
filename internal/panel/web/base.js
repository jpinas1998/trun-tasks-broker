// Lo común a todas las pantallas: pintar, escribir textos y hablar con trun.

// --- Pintar ------------------------------------------------------------------------------
// Cada pantalla devuelve lo que se ve; `pintar` cambia solo lo distinto, así no se pierde ni
// el foco ni lo que se está escribiendo. Todo texto entra como texto: nunca como HTML.

const SVG = 'http://www.w3.org/2000/svg';

export function h(tag, props, ...hijos) {
  const kids = [];
  const meter = k => {
    if (Array.isArray(k)) k.forEach(meter);
    else if (typeof k === 'string' || typeof k === 'number') k !== '' && kids.push({ texto: String(k) });
    else if (k) kids.push(k);
  };
  hijos.forEach(meter);
  return { tag, props: props || {}, kids, key: props?.key };
}

function crear(v, svg) {
  if (v.texto !== undefined) return v.el = document.createTextNode(v.texto);
  svg ||= v.tag === 'svg';
  const el = v.el = svg ? document.createElementNS(SVG, v.tag) : document.createElement(v.tag);
  for (const k in v.props) poner(el, k, v.props[k], undefined);
  for (const k of v.kids) el.appendChild(crear(k, svg));
  v.props.alCrear?.(el);
  return el;
}

function poner(el, k, v, antes) {
  if (k === 'key' || k === 'alCrear' || v === antes && k !== 'marcado' && k !== 'valor' && k !== 'estilo') return;
  if (k.startsWith('on')) el[k] = v || null;
  else if (k === 'valor') {
    if (v !== antes || el !== document.activeElement) if (el.value !== String(v)) el.value = v;
  } else if (k === 'marcado') el.checked !== !!v && (el.checked = !!v);
  else if (k === 'estilo') {
    for (const p in antes || {}) if (!(p in (v || {}))) el.style.removeProperty(p);
    for (const p in v || {}) if (v[p] !== antes?.[p]) el.style.setProperty(p, v[p]);
  } else if (k.startsWith('aria-') || k === 'tabindex') v == null ? el.removeAttribute(k) : el.setAttribute(k, v);
  else if (v == null || v === false) el.removeAttribute(k);
  else el.setAttribute(k, v === true ? '' : v);
}

const mismo = (a, b) => a.tag === b.tag && a.key === b.key;

function cambiar(a, b, svg) {
  const el = b.el = a.el;
  if (b.texto !== undefined) {
    if (a.texto !== b.texto) el.data = b.texto;
    return;
  }
  svg ||= b.tag === 'svg';
  for (const k in a.props) if (!(k in b.props)) poner(el, k, undefined, a.props[k]);
  hijos(el, a.kids, b.kids, svg);
  for (const k in b.props) poner(el, k, b.props[k], a.props[k]); // detrás: un <select> necesita sus opciones
}

function hijos(el, antes, ahora, svg) {
  const libres = new Set(antes);
  const claves = new Map(antes.filter(v => v.key !== undefined).map(v => [v.key, v]));
  let i = 0, sitio = el.firstChild;
  for (const v of ahora) {
    let a;
    if (v.key !== undefined) a = claves.get(v.key);
    else {
      while (i < antes.length && (!libres.has(antes[i]) || antes[i].key !== undefined)) i++;
      a = antes[i];
    }
    if (a && libres.has(a) && mismo(a, v)) {
      libres.delete(a);
      cambiar(a, v, svg);
    } else crear(v, svg);
    if (v.el === sitio) sitio = sitio.nextSibling;
    else el.insertBefore(v.el, sitio);
  }
  for (const v of libres) if (v.el.parentNode === el) el.removeChild(v.el);
}

const pintados = new WeakMap();
export function pintar(el, ...vs) {
  const v = h('x', null, ...vs), foco = document.activeElement;
  hijos(el, pintados.get(el) || [], v.kids, false);
  pintados.set(el, v.kids);
  if (foco && foco !== document.activeElement && foco.isConnected) foco.focus({ preventScroll: true });
  if (toca === null && (!foco || foco === document.body || foco.isConnected)) return;
  const id = toca;
  toca = null;
  queueMicrotask(() => { // detrás de quien lo pide al crearse
    if (id === null && document.activeElement !== document.body) return;
    const x = id && document.getElementById(id);
    (x || document.querySelector('h1'))?.focus({ preventScroll: !x });
  });
}

// enfoca dice dónde va el foco al pintar: a lo que tenga ese id o, si no está, al título. Al
// título va también, sin pedirlo, si desaparece lo que lo tenía (R-19).
let toca = null;
export const enfoca = (id = '') => { toca = id; };

// --- Piezas ------------------------------------------------------------------------------

export const TRAZOS = {
  bien: 'M4 10.5l4 4 8-9', mal: 'M5 5l10 10M15 5L5 15', aviso: 'M10 4v7.5M10 15.5v.1', sube: 'M10 16V4M5 9l5-5 5 5', baja: 'M10 4v12M5 11l5 5 5-5',
};
export const trazo = (n, t = 20, dice, clase) => h('svg', { width: t, height: t, viewBox: '0 0 20 20', class: clase, ...(dice ? { role: 'img', 'aria-label': dice } : { 'aria-hidden': 'true' }) },
  h('path', { d: TRAZOS[n], fill: 'none', stroke: 'currentColor', 'stroke-width': 1.7, 'stroke-linecap': 'round', 'stroke-linejoin': 'round' }));

export const T = 'M9 3H14.75V20.2A3.3 3.3 0 0 0 18.05 23.5H23V29H18A9 9 0 0 1 9 20V15H2V9.5H9Z';

export function boton(texto, onclick, clase = '', props) {
  return h('button', { type: 'button', class: `boton ${clase}`, onclick, ...props }, texto);
}
export const enlace = (texto, href, clase = '', props) => h('a', { href, class: `boton ${clase}`, ...props }, texto);

export function titular(a, b, ...dcha) {
  dcha = dcha.flat().filter(Boolean);
  return h('div', { class: 'titular' }, h('h1', { tabindex: '-1' }, a, b && h('span', null, ' ', b)), dcha.length > 0 && h('div', { class: 'acciones' }, dcha));
}

export function seccion(id, titulo, cuerpo, dcha, clase = '') {
  return h('section', { 'aria-labelledby': id, class: `seccion ${clase}`, key: id }, h('div', { class: 'cabeza' }, h('h2', { id }, titulo), dcha), cuerpo);
}

export const cuadro = (color, clase = '') => h('span', { 'aria-hidden': 'true', class: `cuadro ${clase}`, estilo: { '--c': color } });

export function selector(nombre, ops, ahora, elegir) {
  return h('div', { role: 'group', 'aria-label': nombre, class: 'selector' },
    ops.map(([k, t]) => h('button', { type: 'button', key: k, 'aria-pressed': String(k === ahora), onclick: () => elegir(k) }, t)));
}

export function copiar(texto, boton = 'Copiar') {
  return h('button', { type: 'button', class: 'boton', onclick: e => alPortapapeles(texto, e.currentTarget, boton) }, boton);
}
async function alPortapapeles(texto, el, antes) {
  try {
    await navigator.clipboard.writeText(texto);
    el.textContent = 'Copiado';
    decir('Copiado');
  } catch {
    el.textContent = 'No se pudo copiar';
  }
  setTimeout(() => el.isConnected && (el.textContent = antes), 1600);
}

// decir cuenta algo a quien usa un lector de pantalla.
export function decir(t) {
  const d = document.getElementById('dice');
  d.textContent = '';
  setTimeout(() => d.textContent = t, 30);
}

// --- Textos (8.1) ------------------------------------------------------------------------

const num = (x, d = 1) => x.toFixed(d).replace('.', ',');
export const decimal = num;
const dos = n => String(n).padStart(2, '0');
export const cuantos = (n, uno, varios) => `${n} ${n === 1 ? uno : varios}`;
export function dura(ms) {
  ms = Math.max(0, ms);
  const s = ms / 1000;
  if (s < 10) return `${num(Math.floor(s * 10) / 10).replace(',0', '')} s`;
  if (s < 60) return `${Math.floor(s)} s`;
  if (s < 3600) return `${Math.floor(s / 60)} m ${dos(Math.floor(s) % 60)} s`;
  return `${Math.floor(s / 3600)} h ${dos(Math.floor(s / 60) % 60)} m`;
}
// lleva es lo mismo para algo que sigue: sin décimas que bailen.
export const lleva = ms => ms < 60000 ? `${Math.floor(Math.max(0, ms) / 1000)} s` : dura(ms);
export const hora = t => new Date(t).toLocaleTimeString('es', { hour: '2-digit', minute: '2-digit', hour12: false });
export const fecha = t => new Date(t).toLocaleDateString('es', { day: 'numeric', month: 'long' });
export const esHoy = t => new Date(t).toDateString() === new Date().toDateString();
export const cuando = t => esHoy(t) ? hora(t) : new Date(t).toLocaleDateString('es', { day: 'numeric', month: 'numeric' });
export const desde = t => esHoy(t) ? `las ${hora(t)}` : `el ${fecha(t)} a las ${hora(t)}`;
export const lista = xs => xs.length < 2 ? xs.join('') : `${xs.slice(0, -1).join(', ')} ${/^h?i(?!e)/i.test(xs.at(-1)) ? 'e' : 'y'} ${xs.at(-1)}`;
// conOrdenes pone como código lo que va entre acentos graves.
export const conOrdenes = s => s.split('`').map((x, i) => i % 2 ? h('code', { class: 'mono' }, x) : x);
export const mayus = s => s && !/^trun\b/.test(s) ? s[0].toUpperCase() + s.slice(1) : s;
export const punto = s => !s || /[.!?…]$/.test(s) ? s : s + '.';

export const quien = t => t.worktree && !t.suelto ? `${t.repo}@${t.worktree}` : t.repo;
// queHace: el runner, o build y script cuando dicen más que el programa.
export function queHace(t) {
  if (t.suelto) return t.runner ? `${t.runner}, sin proyecto` : 'sin proyecto';
  return t.runner;
}
export const ruta = t => `/trabajos/${encodeURIComponent(t.de)}/${t.id}`;

// --- Hablar con trun -----------------------------------------------------------------------

const GUARDADA = 'trun.llave';
export const llave = {
  get: () => { try { return localStorage.getItem(GUARDADA); } catch { return null; } },
  set: v => { try { v ? localStorage.setItem(GUARDADA, v) : localStorage.removeItem(GUARDADA); } catch { /* sin almacén no hay sesión */ } },
};

export class Fallo extends Error {
  constructor(estado, codigo, texto) { super(texto); this.estado = estado; this.codigo = codigo; }
}
let alPerder = () => {};
export const siPierde = f => alPerder = f;
export const salir = () => alPerder();

const CALLADO = 'trun no responde. Puede estar arrancando.';
export async function api(ruta, metodo = 'GET', cuerpo, opciones) {
  const k = llave.get();
  let r;
  if (vivo.foto && !vivo.conecta) throw new Fallo(0, 'sin_trun', CALLADO); // la llave no va a cualquiera que coja su puerto
  try {
    r = await fetch('/api' + ruta, { method: metodo, headers: { ...(k && { 'X-Trun-Sesion': k }), ...(cuerpo !== undefined && { 'Content-Type': 'application/json' }) },
      body: cuerpo === undefined ? undefined : JSON.stringify(cuerpo), ...opciones });
  } catch (e) {
    if (e.name === 'AbortError') throw e;
    throw new Fallo(0, 'sin_trun', CALLADO);
  }
  if (r.status === 204) return null;
  const b = await r.json().catch(() => ({}));
  if (r.ok) return b;
  if (r.status === 401 && llave.get() === k) alPerder();
  throw new Fallo(r.status, b.codigo, b.error || `Error ${r.status}`);
}
export const post = (ruta, cuerpo = {}) => api(ruta, 'POST', cuerpo);

// --- Lo que se sabe ahora --------------------------------------------------------------------

export const vivo = { foto: null, conecta: false, error: '', vinculo: null, trozos: new Map() };
let repinta = () => {};
export const alRepintar = f => repinta = f;
export const repintar = () => repinta();

export const equipo = k => vivo.foto?.equipos.find(m => m.clave === k);
export const nombreDe = (k, si = 'otro equipo') => equipo(k)?.nombre || si;
export const color = t => {
  const c = t.suelto ? undefined : vivo.foto?.colores[t.proyecto];
  return c === undefined ? 'var(--gris)' : `var(--p${c % 8})`;
};

// intentar hace algo y, si falla, lo dice en la pantalla.
export async function intentar(f, sitio) {
  sitio.error = '';
  repintar();
  try {
    return await f();
  } catch (e) {
    if (e.name !== 'AbortError') {
      sitio.error = punto(mayus(e.message));
      decir(sitio.error);
    }
  } finally {
    repintar();
  }
}
// cancelar un trabajo tarda lo que tarde él en parar: hasta entonces se dice que está en ello.
const cancelados = new Map();
export const cancelando = (de, id) => Date.now() - (cancelados.get(`${de}/${id}`) || 0) < 30000;
export const cancelar = (de, id, sitio) => intentar(async () => {
  cancelados.set(`${de}/${id}`, Date.now());
  try {
    await post(`/jobs/${encodeURIComponent(de)}/${id}/cancel`);
    decir('Cancelando');
  } catch (e) {
    cancelados.delete(`${de}/${id}`);
    throw e;
  }
}, sitio);
export const dichoMal = sitio => sitio.error && h('p', { class: 'mal', role: 'alert' }, sitio.error);

export function ir(a, props) {
  dispatchEvent(new CustomEvent('ir', { detail: { a, ...props } }));
}
