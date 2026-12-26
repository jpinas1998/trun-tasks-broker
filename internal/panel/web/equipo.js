// Un equipo: sus núcleos, su CPU, por dónde se llega, qué puede hacer y cómo está (R-13).
import { h, vivo, api, post, boton, titular, seccion, cuadro, color, equipo as buscar, desde, mayus, punto, lista, decimal, cuantos, intentar, dichoMal, repintar, ir, copiar, decir, enfoca } from '/base.js';
import { nucleos, noRecibe, via } from '/ahora.js';

const ORDINAL = ['primero', 'segundo', 'tercero', 'cuarto', 'quinto', 'sexto', 'séptimo', 'octavo'];
const SISTEMA = { macos: 'macOS', linux: 'Linux', windows: 'Windows' };
const par = (a, b, si, key) => h('li', { class: 'par', key }, h('span', null, a), h('span', { class: si ? 'si' : '' }, b));

function grafica(m, alto) {
  const cs = m.cpu_hora || [], n = Math.max(cs.length, 2), y = c => 60 - Math.max(1, Math.min(99, c)) * 0.6, hay = cs.filter(c => c >= 0);
  const tramos = [[]]; // los minutos que estuvo dormido (-1) son un hueco
  (cs.length > 1 ? cs : [m.cpu, m.cpu]).forEach((c, i) => c < 0 ? tramos.push([]) : tramos.at(-1).push(`${(300 * (60 - n + 1 + i) / 60).toFixed(1)},${y(c).toFixed(1)}`));
  return h('svg', { class: 'grafica', viewBox: '0 0 300 60', preserveAspectRatio: 'none', role: 'img', 'aria-label': hay.length ? `CPU de ${m.nombre} en la última hora, entre ${Math.min(...hay)} y ${Math.max(...hay)} %; ahora, ${m.cpu} %` : `CPU de ${m.nombre}: ahora, ${m.cpu} %` },
    h('line', { x1: 0, y1: y(alto), x2: 300, y2: y(alto), 'vector-effect': 'non-scaling-stroke' }), tramos.filter(t => t.length > 1).map(t => h('polyline', { points: t.join(' '), 'vector-effect': 'non-scaling-stroke' })));
}

export function equipo(clave) {
  const s = { error: '', seguro: false, borrar: false, nombra: null, n: null, redes: null, ps: null };
  let abierto = true, estaba = '', cambios = -1, reloj = 0;

  const redes = async () => { try { const x = await api(`/machines/${clave}/networks`); if (abierto) s.redes = x; } catch { s.redes = null; } repintar(); };
  const proyectos = async () => { try { const x = await api(`/machines/${clave}/projects`); if (abierto) s.ps = x; } catch { if (vivo.conecta) s.ps ||= []; } repintar(); };
  function mirar() {
    const m = buscar(clave);
    if (!m) return;
    if (m.estado !== estaba && !m.yo) { estaba = m.estado; if (m.estado !== 'caida') redes(); }
    const c = vivo.foto.cambios + JSON.stringify(m.marcas || []);
    if (c !== cambios) { cambios = c; proyectos(); }
    if (s.n === m.presupuesto) s.n = null;
  }
  mirar();

  const dejar = () => { s.nombra = null; enfoca('nombrar'); repintar(); };
  const nombrar = e => {
    e.preventDefault();
    const nombre = s.nombra.trim();
    if (!nombre || nombre === buscar(clave).nombre) return dejar();
    intentar(async () => { await post(`/machines/${clave}/rename`, { nombre }); s.nombra = null; enfoca('nombrar'); decir('Nombre cambiado'); }, s);
  };
  const quitar = () => intentar(async () => {
    await post(`/machines/${clave}/unlink`, { borrar: s.borrar });
    ir('/equipos');
  }, s);

  // Lo que se cortaría: lo que corre en él para otros y lo suyo que corre en otros.
  const corta = m => vivo.foto.trabajos.filter(t => t.equipo && t.estado !== 'en_cola' && (t.de === clave) !== (t.equipo === clave)).map(t => `${t.runner} de ${t.repo}`);

  function confirmar(m) {
    const xs = corta(m), que = m.yo ? 'Salir del grupo' : 'Desvincular';
    return h('section', { role: 'alertdialog', 'aria-label': m.yo ? que : `${que} ${m.nombre}`, class: 'caja sobre', key: 'seguro' },
      h('div', null, h('h2', null, m.yo ? '¿Salir del grupo?' : `¿Desvincular ${m.nombre}?`),
        h('p', { class: 'nota' }, m.yo ? 'Este equipo se queda solo, con sus ajustes. Los demás siguen juntos.' : 'Ni él ni tus otros equipos podrán mandarse trabajos.'),
        xs.length > 0 && h('p', null, `Tiene ${cuantos(xs.length, 'trabajo', 'trabajos')} en marcha y se ${xs.length === 1 ? 'cortará' : 'cortarán'}: ${lista(xs)}.`)),
      !m.yo && h('label', { class: 'marcar' }, h('input', { type: 'checkbox', marcado: s.borrar, onchange: e => { s.borrar = e.target.checked; } }), 'Borrar también las copias de tu código que tiene'),
      h('div', { class: 'acciones' }, boton(que, quitar, 'peligro'), boton('No', () => { s.seguro = false; enfoca('quitar'); repintar(); }, '', { alCrear: el => queueMicrotask(() => el.focus()) })));
  }

  function puede() {
    if (!s.ps) return h('p', { class: 'nota' }, 'Mirando…');
    if (!s.ps.length) return h('p', { class: 'nota' }, 'Aparecerá aquí cuando lances algún trabajo.');
    const uno = p => {
      const q = p.marcas?.[0];
      const que = p.falta ? (SISTEMA[p.falta] ? `Necesita ${SISTEMA[p.falta]}` : `Le falta ${p.falta}`) : q ? mayus(q.falta ? `Le falta ${q.falta}` : q.motivo) + (q.runner ? ` (${q.runner})` : '') : 'Listo';
      return par([cuadro(color(p), 'chico'), p.nombre], [que, que !== 'Listo' && !SISTEMA[p.falta] && boton('Volver a probar', () => intentar(async () => { await post(`/machines/${clave}/retry`, { proyecto: p.proyecto }); decir('Se volverá a probar'); }, s), 'texto', { 'aria-label': `Volver a probar ${p.nombre}` })], que !== 'Listo', p.proyecto);
    };
    return [h('ul', { class: 'lista' }, s.ps.map(uno)), h('p', { class: 'nota' }, 'Lo que no puede hacer se lo da a otro equipo.')];
  }

  return {
    clase: 'ancha',
    titulo: () => buscar(clave)?.nombre || 'Un equipo',
    cierra() { abierto = false; },
    cambia(ev) {
      if (ev === 'conexion') { cambios = -1; estaba = ''; } // lo que no llegó, se pide otra vez
      if (ev === 'estado') mirar();
    },
    late() {
      if (++reloj % 20 === 0 && s.redes) redes();
      return false;
    },
    ver() {
      const f = vivo.foto, i = f.equipos.findIndex(m => m.clave === clave), m = f.equipos[i];
      if (!m) return [titular('Ese equipo no está.', 'Puede que lo hayas desvinculado.'), h('div', { class: 'pie' }, h('a', { href: '/equipos', class: 'boton principal' }, 'Ver tus equipos'))];
      const cae = m.estado === 'caida', no = noRecibe(m), solo = f.equipos.length < 2, alto = JSON.parse(f.ajustes.cpu || '[85,70]')[0];
      const orden = f.modo === 'orden' && !solo ? `El ${ORDINAL[i] || `${i + 1}.º`} de tu lista.` : '';
      const sub = cae ? `Sin conexión desde ${m.desde ? desde(m.desde) : 'hace rato'}.` : m.yo ? (orden ? `Este equipo. ${orden}` : 'Este equipo.') : orden || `${via(m)}.`;
      const total = m.nucleos_logicos, n = s.n ?? m.presupuesto;
      const redesDe = s.redes || {}, vias = [['wifi local', 'Wifi local'], ['Tailscale', 'Tailscale']];
      return [
        titular(m.nombre, sub, boton('Cambiar el nombre', () => { s.nombra = m.nombre; repintar(); }, '', { key: 'nombra', id: 'nombrar' }), !solo && boton(m.yo ? 'Salir del grupo' : 'Desvincular', () => { s.seguro = true; repintar(); }, 'rojo', { key: 'quitar', id: 'quitar' })),
        dichoMal(s),
        s.nombra !== null && h('form', { class: 'renombrar', key: 'nombre', onsubmit: nombrar }, h('label', null, h('span', { class: 'fuerte' }, 'Nombre'), h('input', { type: 'text', class: 'linea-texto', maxlength: '40', autocomplete: 'off', spellcheck: 'false', valor: s.nombra, oninput: e => { s.nombra = e.target.value; }, onkeydown: e => { if (e.key === 'Escape') dejar(); }, alCrear: el => queueMicrotask(() => { el.focus(); el.select(); }) })),
          h('button', { type: 'submit', class: 'boton principal' }, 'Guardar'), boton('Cancelar', dejar)),
        s.seguro && confirmar(m),
        cae && h('p', { class: 'nota', key: 'cae' }, 'Esto es lo último que se sabe de él. Se conecta solo en cuanto responda.'),
        no && !cae && h('p', { class: 'nota', key: 'no' }, `Ahora no recibe trabajos: ${{ 'No se usa': 'tiene «Usar» apagado', 'Otra versión': 'lleva otra versión de trun', 'Poco disco': 'le queda poco disco' }[no] || `tiene la ${no}`}.`),
        h('section', { 'aria-label': 'Núcleos', class: 'ncl', key: 'nucleos' }, nucleos(s.n === null || cae ? m : { ...m, presupuesto: n }, 'gordos'),
          !cae && h('div', { class: 'mando' }, h('label', { for: 'nuc' }, h('span', { class: 'fuerte' }, 'Núcleos para trun'), h('br'), h('span', { class: 'seg' }, 'Los demás quedan siempre libres para ti.')),
            h('span', { class: 'desliz' }, h('input', { id: 'nuc', type: 'range', min: 1, max: total, valor: n, 'aria-valuetext': `${n} de ${total}`, oninput: e => { s.n = Number(e.target.value); repintar(); },
              onchange: e => { const v = Number(e.target.value); intentar(async () => { try { await post(`/machines/${clave}/cores`, { nucleos: v }); } catch (x) { s.n = null; throw x; } }, s); } }), h('output', { for: 'nuc' }, `${n} de ${total}`)))),
        h('div', { class: 'columnas', key: 'uno' },
          seccion('cpu', 'CPU, última hora', cae ? h('p', { class: 'nota' }, 'No se sabe hasta que vuelva.') : [grafica(m, alto), h('p', { class: 'nota' }, `Ahora al ${m.cpu} %. La línea de puntos es el ${alto} %, donde deja de recibir trabajos.`)]),
          !m.yo && seccion('red', 'Por dónde vamos', cae ? h('p', { class: 'nota' }, 'Ahora no se llega por ninguna.') : [h('ul', { class: 'lista' }, vias.map(([k, t]) => {
            const usa = m.red === k, ms = redesDe[k] ?? (usa ? m.latencia_ms : null);
            return par(t, usa ? `${ms ? `${Math.round(ms)} ms, ` : ''}en uso` : ms ? `${Math.round(ms)} ms, de reserva` : s.redes ? 'No se llega' : 'Mirando…', usa, k);
          })), h('p', { class: 'nota' }, m.aviso ? punto(mayus(m.aviso)) : 'Si hay wifi en común, siempre por ella.')]),
          m.yo && seccion('cla', 'Claude Code', h('p', { class: 'nota' }, !m.claude.carpetas ? 'No está en este equipo.' : m.claude.con === m.claude.carpetas ? 'Con el aviso puesto: sus agentes saben pedir turno.' : ['Sin el aviso. Se pone en ', h('a', { href: '/ajustes' }, 'Ajustes'), '.']))),
        h('div', { class: 'columnas', key: 'dos' },
          seccion('pro', 'Qué puede hacer', puede()),
          seccion('est', 'Estado', [h('ul', { class: 'lista' },
            par(`trun ${m.version.split('+')[0]}`, m.estado === 'otra_version' ? m.actualizando ? 'Actualizando…' : ['Otra versión', boton('Actualizarlo', () => intentar(() => post(`/machines/${clave}/update`), s), 'texto')] : cae ? '' : 'Al día', m.estado === 'otra_version', 'v'),
            m.actualizando && h('li', { class: 'par', key: 'va' }, h('span', { class: 'seg' }, 'Se aplica cuando acabe lo que haya en marcha.')),
            par('Al encender', m.arranque === 'solo' ? 'Arranca solo' : 'Hay que abrirlo', m.arranque !== 'solo', 'a'),
            m.sin_sesion && par('Al cerrar la sesión', ['Se para', copiar(m.sin_sesion, 'Copiar la orden')], true, 's'),
            m.ram_gb && par('RAM', `${decimal(m.ram_usada_gb || 0)} de ${Math.round(m.ram_gb)} GB`, false, 'r'),
            m.disco_gb && par('Disco', `${Math.round(m.disco_gb).toLocaleString('es')} GB libres`, no === 'Poco disco', 'd')),
          h('details', null, h('summary', null, 'Detalles técnicos'), h('p', { class: 'nota' }, `${SISTEMA[m.sistema] || m.sistema}, ${total} hilos. ${(m.capacidades || []).filter(c => !SISTEMA[c]).join(', ')}.`))])),
      ];
    },
  };
}
