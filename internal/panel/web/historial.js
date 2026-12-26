// Historial: cómo va hoy, la línea de tiempo, los terminados y lo que más gasta (R-10).
import { h, vivo, api, boton, titular, seccion, selector, cuadro, trazo, color, quien, queHace, ruta, dura, decimal, hora, cuando, desde, nombreDe, cuantos, repintar, dichoMal, lleva } from '/base.js';
import { acaba } from '/trabajo.js';
import { lanzar } from '/ahora.js';

const PERIODOS = { h1: [60, 'Última hora', '1 h'], h6: [360, 'Últimas 6 horas', '6 h'], h24: [1440, 'Últimas 24 horas', '24 h'] };
const CAPA = 23, ALTO = 18, MIN = 42; // cada barra mide 18 px, y 5 de hueco
const PAGINA = 20;

const COLUMNAS = [ // nombre, valor para ordenar, texto
  ['Proyecto', f => f.repo.toLowerCase(), null], ['Veces', f => f.ejecuciones, f => f.ejecuciones], ['Media', f => f.media_s, f => dura(f.media_s * 1000)],
  ['Máximo', f => f.maximo_s, f => dura(f.maximo_s * 1000)], ['Fallan', f => f.fallos_pct, f => `${Math.round(f.fallos_pct)} %`], ['Horas', f => f.horas_cpu, f => decimal(f.horas_cpu)],
];

// repartir pone en filas distintas las barras que se pisan.
export function repartir(bs, desde, hasta) {
  const T = hasta - desde, filas = [];
  const r = bs.map(b => {
    const i = Math.max(0, (b.inicio - desde) / T), f = Math.min(1, ((b.fin || hasta) - desde) / T);
    return { ...b, izq: i * 100, ancho: Math.max(0.35, (f - i) * 100) };
  }).sort((a, b) => a.izq - b.izq);
  for (const b of r) {
    let n = filas.findIndex(fin => fin <= b.izq);
    if (n < 0) n = filas.length;
    filas[n] = b.izq + b.ancho + 0.15;
    b.fila = n;
  }
  return { barras: r, filas: filas.length };
}

function nombra(b, hasta) {
  const que = `${queHace(b)} en ${quien(b)}`, t = b.fin ? dura(b.fin - b.inicio) : lleva(hasta - b.inicio);
  if (b.estado === 'cortado' && b.fin) return `${que}, se cortó a las ${hora(b.fin)}${b.despues ? ` y siguió en ${b.despues}` : ''}`;
  if (!b.fin) return `${que}, en marcha, ${t}`;
  return `${que}, ${t}, ${{ ok: 'correcto', cancelado: 'cancelado', timeout: 'agotó su tiempo' }[b.estado] || (b.mal ? 'con fallos' : 'correcto')}`;
}

let dejado = null; // como estaba al salir: «Atrás» lo devuelve igual

export function historial() {
  const q = new URLSearchParams(location.search);
  const s = { rango: PERIODOS[q.get('periodo')] ? q.get('periodo') : 'h1', ver: q.get('ver') === 'mal' ? 'mal' : 'todos', orden: 5, baja: true, error: '', linea: null, cuentas: null, ts: null, mas: false, foco: {} };
  let abierto = true, cambios = -1, corren = '', reloj = 0, dir = location.search;
  if (vivo.vuelve && dejado?.dir === dir) Object.assign(s, dejado.s);

  const pedir = async (f, ruta) => {
    try {
      const x = await api(ruta);
      if (abierto) f(x);
      s.error = '';
    } catch (e) { s.error = e.message; }
    repintar();
  };
  const linea = () => { const r = s.rango; return pedir(x => { if (r === s.rango) s.linea = x; }, `/timeline?minutes=${PERIODOS[r][0]}`); };
  const cuentas = () => pedir(x => s.cuentas = x, '/stats?days=7');
  const k = t => `${t.de}/${t.id}`;
  const lista = () => {
    const v = s.ver;
    return pedir(x => {
      if (v !== s.ver) return;
      if (s.lee) { s.ts = null; s.lee = false; } // se ha cambiado de lista
      const hay = new Set(x.trabajos.map(k)), une = s.ts?.some(t => hay.has(k(t)));
      s.mas = une ? s.mas || x.mas && s.ts.length <= PAGINA : x.mas; // lo que ya se había pedido de más sigue
      s.ts = une ? [...x.trabajos, ...s.ts.filter(t => !hay.has(k(t)))] : x.trabajos;
    }, `/jobs?state=${v === 'mal' ? 'failed' : 'finished'}&n=${PAGINA}`);
  };
  const mas = () => pedir(x => {
    const hay = new Set(s.ts.map(k));
    s.ts = [...s.ts, ...x.trabajos.filter(t => !hay.has(k(t)))];
    s.mas = x.mas;
  }, `/jobs?state=${s.ver === 'mal' ? 'failed' : 'finished'}&n=${PAGINA + 5}&before=${new Date(s.ts.at(-1).t_fin).getTime() + 1}`);

  function mirar() {
    const f = vivo.foto;
    if (!f) return;
    if (f.cambios !== cambios) {
      cambios = f.cambios;
      cuentas();
      lista();
      linea();
      return;
    }
    const c = f.trabajos.map(t => `${k(t)}${t.estado}${t.equipo}`).join();
    if (c !== corren) linea();
    corren = c;
  }
  mirar();

  const poner = () => { history.replaceState(null, '', location.pathname + (s.rango !== 'h1' || s.ver !== 'todos' ? '?' + new URLSearchParams({ ...(s.rango !== 'h1' && { periodo: s.rango }), ...(s.ver !== 'todos' && { ver: 'mal' }) }) : '')); dir = location.search; };

  // Un solo paso de tabulador por equipo; entre sus barras, con las flechas.
  function flechas(e, m, bs) {
    const d = { ArrowLeft: -1, ArrowRight: 1, Home: -1e9, End: 1e9 }[e.key];
    if (!d) return;
    e.preventDefault();
    const i = Math.min(bs.length - 1, Math.max(0, bs.findIndex(b => k(b) + b.inicio === s.foco[m]) + d));
    s.foco[m] = k(bs[i]) + bs[i].inicio;
    repintar();
    const el = e.currentTarget;
    queueMicrotask(() => el.querySelector('[tabindex="0"]')?.focus());
  }

  function carril(clave, nombre, bs, desde, hasta) {
    const { barras, filas } = repartir(bs, desde, hasta), alto = Math.max(MIN, filas * CAPA - (CAPA - ALTO));
    const sube = filas === 1 ? (MIN - ALTO) / 2 : 0;
    if (!barras.some(b => k(b) + b.inicio === s.foco[clave])) s.foco[clave] = barras.length ? k(barras.at(-1)) + barras.at(-1).inicio : '';
    return h('div', { class: 'carril', key: clave }, h('span', { id: 'c-' + clave }, nombre),
      h('div', { role: 'group', 'aria-labelledby': 'c-' + clave, estilo: { height: alto + 'px' }, onkeydown: e => flechas(e, clave, barras) },
        barras.map(b => {
          const t = nombra(b, hasta), id = k(b) + b.inicio;
          return h('a', { key: id, href: ruta(b), title: t, 'aria-label': t, tabindex: id === s.foco[clave] ? '0' : '-1', onfocus: () => { if (s.foco[clave] !== id) { s.foco[clave] = id; repintar(); } },
            class: 'barra' + (b.mal && b.estado !== 'cortado' ? ' mal' : '') + (b.estado === 'cortado' ? ' cortada' : ''),
            estilo: { left: `min(${Math.min(b.izq, 100 - b.ancho)}%, calc(100% - 4px))`, width: b.ancho + '%', top: sube + b.fila * CAPA + 'px', '--c': color(b) } }, b.mal && b.estado !== 'cortado' && b.ancho > 1.2 && trazo('mal', 11));
        })));
  }

  function tiempo() {
    const x = s.linea;
    if (!x) return h('p', { class: 'nota' }, 'Leyendo el historial…');
    const hasta = Math.max(Date.now(), x.hasta), min = PERIODOS[s.rango][0] * 60000, ini = hasta - min;
    const ps = new Map();
    for (const bs of Object.values(x.equipos)) for (const b of bs) if ((b.fin || hasta) >= ini) ps.set(b.suelto ? '' : b.proyecto, b);
    const caidos = vivo.foto.equipos.filter(m => m.estado === 'caida' && m.desde);
    return [h('div', { class: 'desliza', tabindex: '-1', alCrear: el => queueMicrotask(() => { el.scrollLeft = el.scrollWidth; }) }, // en pantallas estrechas, lo último primero
      vivo.foto.equipos.map(m => carril(m.clave, m.nombre, (x.equipos[m.clave] || []).filter(b => (b.fin || hasta) >= ini), ini, hasta)),
      h('div', { class: 'horas', 'aria-hidden': 'true' }, [0, 1, 2, 3].map(i => h('span', null, hora(ini + min * i / 4))), h('span', null, 'ahora'))),
    ps.size > 0 && h('div', { class: 'leyenda' }, [...ps].sort((a, b) => a[0] === '' ? 1 : b[0] === '' ? -1 : a[1].repo.localeCompare(b[1].repo)).map(([p, b]) => h('span', { key: p || '-' }, cuadro(color(b), 'chico'), p ? b.repo : 'sin proyecto')),
      h('span', { key: 'mal' }, cuadro('', 'fallo'), 'con fallos')),
    caidos.length > 0 && h('div', { class: 'notas' }, caidos.map(m => h('p', { class: 'nota', key: m.clave }, `Falta lo lanzado desde ${m.nombre} desde ${desde(m.desde)}.`)))];
  }

  const fila = t => h('li', { class: 'fila', key: k(t) },
    h('span', { class: 'que', title: t.cmd_original }, cuadro(color(t)), h('span', null, h('a', { href: ruta(t) }, quien(t)), ' ', h('span', { class: 'seg' }, queHace(t)))),
    h('span', { class: 'donde' }, `${nombreDe(t.maquina_clave || t.de, t.maquina)}${t.relanzado_de ? ', relanzado' : ''}${t.repetido ? ', repetido' : ''}`),
    h('span', { class: 'sale' + (t.mal ? ' mal' : '') }, acaba(t)), h('span', { class: 'hora' }, cuando(t.t_fin)));

  function tabla(fs) {
    const [, valor] = COLUMNAS[s.orden];
    const o = [...fs].sort((a, b) => (valor(a) < valor(b) ? -1 : valor(a) > valor(b) ? 1 : 0) * (s.baja ? -1 : 1));
    return h('div', { class: 'desliza' }, h('table', null, h('thead', null, h('tr', null, COLUMNAS.map(([t], i) => h('th', { scope: 'col', 'aria-sort': i === s.orden ? (s.baja ? 'descending' : 'ascending') : null },
      h('button', { type: 'button', onclick: () => { s.baja = i === s.orden ? !s.baja : i > 0; s.orden = i; repintar(); } }, t))))),
    h('tbody', null, o.slice(0, 12).map(f => h('tr', { key: (f.proyecto || f.repo) + f.runner }, COLUMNAS.map(([, , ver], i) => h('td', null, i ? ver(f) : h('span', { class: 'p' }, cuadro(color({ proyecto: f.proyecto, suelto: !f.proyecto }), 'chico'), h('span', null, f.repo, ' ', h('span', { class: 'seg' }, f.runner))))))))));
  }

  return {
    titulo: () => 'Historial',
    cierra() {
      abierto = false;
      dejado = { dir, s: { linea: s.linea, cuentas: s.cuentas, ts: s.lee ? null : s.ts, mas: s.mas, orden: s.orden, baja: s.baja } };
    },
    cambia(ev) {
      if (ev === 'conexion') cambios = -1; // lo que no llegó, se pide otra vez
      if (ev === 'estado') mirar();
    },
    late: () => ++reloj % 5 === 0,
    ver() {
      const c = s.cuentas;
      if (!c || !s.ts) return [titular('Historial.'), dichoMal(s)];
      const nada = !c.filas.length && !s.ts.length && s.ver === 'todos';
      if (nada) return [titular('Todavía no hay trabajos.', 'Aquí se ve lo que ya ha terminado.'), dichoMal(s), lanzar()];
      const { hoy } = c, max = Math.max(1, ...hoy.equipos.map(m => m.n));
      return [
        titular(hoy.trabajos ? `${cuantos(hoy.trabajos, 'trabajo', 'trabajos')} hoy, ${hoy.fallos ? `${hoy.fallos} con fallos` : 'ninguno con fallos'}.` : 'Hoy, ningún trabajo todavía.', hoy.trabajos ? (hoy.espera_s < 1 ? 'Salieron sin esperar.' : `Esperaron ${dura(hoy.espera_s * 1000)} de media.`) : ''),
        dichoMal(s),
        seccion('lt', PERIODOS[s.rango][1], tiempo(), selector('Periodo', Object.entries(PERIODOS).map(([k, v]) => [k, v[2]]), s.rango, r => { s.rango = r; s.linea = null; poner(); linea(); repintar(); })),
        seccion('te', 'Terminados', [s.ts.length ? h('ul', { class: 'lista' }, s.ts.map(fila)) : h('p', { class: 'nota' }, s.ver === 'mal' ? 'Ninguno ha fallado.' : 'Ninguno, de los que aún guardan su salida.'), s.mas && h('div', null, boton('Ver más', mas))],
          selector('Cuáles', [['todos', 'Todos'], ['mal', 'Solo los que fallan']], s.ver, v => { s.ver = v; s.lee = true; poner(); lista(); repintar(); })),
        h('div', { class: 'columnas', key: 'cuentas' },
          seccion('mc', 'Lo que más CPU gasta en 7 días', c.filas.length ? tabla(c.filas) : h('p', { class: 'nota' }, 'Nada en los últimos 7 días.'), null, 'grande'),
          seccion('qn', 'Quién ha trabajado hoy', h('ul', { class: 'quien' }, hoy.equipos.map(m => h('li', { key: m.clave }, h('div', null, h('span', null, m.nombre), h('span', null, m.n)), h('div', { class: 'largo', 'aria-hidden': 'true', estilo: { width: m.n / max * 100 + '%', 'min-width': m.n ? '2px' : '0' } })))), null, 'chica')),
      ];
    },
  };
}
