// Ajustes: valen para todos los equipos y se guardan solos (R-15, R-16 y R-25).
import { h, vivo, api, post, boton, titular, intentar, dichoMal, repintar, copiar, cuantos, lista, decir, salir, enfoca } from '/base.js';

export function ajustes() {
  const s = { guardado: null, cpu: null, valor: {}, mal: {}, borra: null, cuenta: {}, va: {}, texto: '', aviso: '', sitio: {} };
  let quita = null;
  const textos = () => api('/agents').then(x => { s.texto = x.texto; repintar(); }).catch(() => {});
  textos();

  // Lo que pasa con un ajuste se dice en su fila, que es donde se está mirando.
  const sitio = id => s.sitio[id] ||= { error: '' };
  const dicho = (id, t) => {
    s.guardado = { id, t };
    decir(t);
    clearTimeout(quita);
    quita = setTimeout(() => { s.guardado = null; repintar(); }, 4000);
  };
  const guardar = (id, ajustes, dias) => intentar(async () => {
    await api('/config', 'PATCH', { ajustes, dias }); // dias: con los que se ha visto lo que se borra
    dicho(id, 'Guardado');
  }, sitio(id));

  const puesto = () => {
    const a = vivo.foto.ajustes, cpu = JSON.parse(a.cpu || '[85,70]');
    return { ...a, cpu, vez: JSON.parse(a.a_la_vez || '"repo"') };
  };

  // Los límites de CPU son un solo ajuste: si uno alcanza al otro, lo empuja.
  function limite(i, v) {
    const p = [...(s.cpu || puesto().cpu)];
    p[i] = v;
    if (i === 0) p[1] = Math.min(p[1], v - 5);
    else p[1] = Math.min(v, p[0] - 5);
    s.cpu = p;
    repintar();
  }
  const deslizador = (id, i, min, max) => {
    const v = (s.cpu || puesto().cpu)[i];
    return h('span', { class: 'desliz' }, h('input', { id, type: 'range', min, max, valor: v, 'aria-valuetext': `${v} %`, oninput: e => limite(i, Number(e.target.value)),
      onchange: async () => { const p = s.cpu; if (p) { await guardar(id, { cpu: JSON.stringify(p) }); if (s.cpu === p) s.cpu = null; repintar(); } } }), h('output', { for: id }, `${v} %`));
  };

  // Un campo se guarda al salir de él o con Intro. Lo que no vale se dice y no se guarda.
  function campo(id, unidad, ahora, lee, dejar) {
    const mal = s.mal[id];
    if (s.va[id] === ahora || sitio(id).error) delete s.va[id]; // ya vale, o no se ha podido
    const listo = e => {
      const t = e.target.value.trim(), v = lee(t);
      if (typeof v === 'string') {
        s.valor[id] = t;
        s.mal[id] = v;
        decir(v);
        return repintar();
      }
      delete s.mal[id];
      delete s.valor[id];
      if (v !== ahora && v !== s.va[id]) dejar(v);
      repintar();
    };
    return h('span', { class: 'campo' }, h('input', { id, type: 'text', inputmode: 'decimal', autocomplete: 'off', valor: s.valor[id] ?? String(ahora).replace('.', ','), 'aria-invalid': mal ? 'true' : null, 'aria-describedby': mal ? id + '-mal' : null,
      oninput: e => { s.valor[id] = e.target.value; }, onblur: listo, onkeydown: e => {
        if (e.key === 'Enter') listo(e);
        if (e.key === 'Escape') { delete s.valor[id]; delete s.mal[id]; e.target.value = String(ahora).replace('.', ','); repintar(); }
      } }), h('span', null, unidad));
  }
  const ajuste = (id, titulo, nota, pon, debajo) => h('div', { class: 'ajuste', key: id }, h('div', { class: 'dice' },
    h('div', { class: 't' }, h(typeof pon === 'function' ? 'span' : 'label', typeof pon === 'function' ? null : { for: id }, titulo), s.guardado?.id === id && s.valor[id] === undefined && h('span', { class: 'seg' }, s.guardado.t)), h('div', { class: 'seg' }, nota)),
    h('div', { class: 'pon' }, typeof pon === 'function' ? pon() : pon), (s.mal[id] || sitio(id).error) && h('p', { class: 'todo mal', id: id + '-mal' }, s.mal[id] || sitio(id).error), debajo);

  const segundos = t => {
    const v = Number(t.replace(',', '.'));
    return t !== '' && Number.isFinite(v) && v >= 0 ? v : 'Escribe un número de segundos, como 1,5. No se ha guardado.';
  };
  const dias = t => /^\d+$/.test(t) && Number(t) >= 1 && Number(t) <= 365 ? Number(t) : 'Escribe de 1 a 365 días. No se ha guardado.';

  // Guardar menos días borra: se cuenta cuánto y se pide otro clic (R-15).
  const FILA = { dias_salidas: 'log', dias_copias: 'cop' }, LIMPIA = Object.keys(FILA);
  // Al salir la pregunta, el campo pierde el foco y vuelve a pedir lo mismo: vale una vez.
  const limpiar = (k, v) => s.borra?.k === k && s.borra.v === v ? void (s.valor[FILA[k]] = String(v)) : intentar(async () => {
    const esta = s.cuenta[k] = {};
    // Del otro ajuste, los días que se usan: si espera a una persona, se le pregunta aparte.
    const d = LIMPIA.map((l, i) => l === k ? v : enUso(i));
    const x = await api(`/cleanup?salidas=${d[0]}&copias=${d[1]}`);
    if (s.cuenta[k] !== esta) return;
    if (!x.baja) return guardar(FILA[k], { [k]: String(v) });
    if (s.borra && s.borra.k !== k) delete s.valor[FILA[s.borra.k]]; // la otra se queda sin contestar
    s.borra = { k, v, x };
    s.valor[FILA[k]] = String(v);
  }, sitio(FILA[k]));

  function seBorra(x, hecho) {
    const que = [x.salidas && cuantos(x.salidas, 'salida', 'salidas').replace(/^\d+/, n => Number(n).toLocaleString('es')), x.copias && cuantos(x.copias, 'copia de tu código', 'copias de tu código')].filter(Boolean);
    const uno = x.salidas + x.copias === 1;
    const donde = x.equipos > 1 ? ` en ${x.equipos} equipos` : '';
    const sin = x.sin?.length ? ` ${lista(x.sin)} no ${x.sin.length === 1 ? 'tiene' : 'tienen'} conexión: lo ${x.sin.length === 1 ? 'hará' : 'harán'} al volver.` : '';
    if (!que.length) return (hecho ? 'Ahora no se borraría nada.' : 'Ahora no se borra nada, pero desde hoy se guardará menos tiempo.') + sin;
    return `Se ${hecho ? (uno ? 'borraría' : 'borrarían') : uno ? 'borrará' : 'borrarán'} ${lista(que)}${donde}.${sin}`;
  }

  function confirmar(x, dice, si, no) {
    return h('div', { class: 'todo caja sobre', role: 'alertdialog', 'aria-label': 'Confirmar', key: 'confirma' }, dice, h('div', { class: 'acciones' }, x.salidas || x.copias || x.sin?.length ? boton('Borrar', si, 'peligro') : boton('Guardar', si, 'principal'), boton('No', no, '', { alCrear: s.borra?.x === x ? el => queueMicrotask(() => el.focus()) : null })));
  }
  const bajada = k => s.borra?.k === k && confirmar(s.borra.x, h('p', null, seBorra(s.borra.x)), () => { const { v } = s.borra; s.borra = s.cuenta[k] = null; delete s.valor[FILA[k]]; s.va[FILA[k]] = v; enfoca(FILA[k]); guardar(FILA[k], { [k]: String(v) }, LIMPIA.map(l => l === k ? v : 0)); }, () => { s.borra = s.cuenta[k] = null; s.valor = {}; enfoca(FILA[k]); repintar(); });

  // Lo que ha pedido otro (un agente, el fichero o un grupo que guarda menos) y espera a una
  // persona. trun no sabe quién ha sido.
  function pendiente() {
    const con = vivo.foto.equipos.filter(m => m.limpieza?.pide);
    if (!con.length) return null;
    const p = [pide(0), pide(1)], uno = con.length === 1;
    const cosas = (dias, baja) => lista(['las salidas', 'las copias de tu código'].map((t, i) => baja(i) && `${t} ${cuantos(dias[i], 'día', 'días')}`).filter(Boolean));
    const suma = k => con.filter(m => m.estado !== 'caida').reduce((n, m) => n + (m.limpieza[k] || 0), 0);
    const x = { salidas: suma('salidas'), copias: suma('copias'), equipos: con.filter(m => m.limpieza.salidas || m.limpieza.copias).length, sin: con.filter(m => m.estado === 'caida').map(m => m.nombre) };
    const guarda = ({ limpieza: { usa } }) => cosas(usa, i => p[i] < usa[i]);
    const responde = (si, t) => () => { enfoca(); intentar(async () => { await post('/cleanup', { si, dias: p }); dicho('arriba', t); }, sitio('arriba')); };
    return confirmar(x, [h('p', { key: 'pide' }, `Se ha pedido guardar menos tiempo: ${cosas(p, i => con.some(m => p[i] < m.limpieza.usa[i]))}. ${uno ? `Ahora se guardan ${guarda(con[0])}. ${seBorra(x, true)} ` : ''}Hasta que lo decidas, no se borra nada de más.`),
      !uno && h('ul', { class: 'lista', key: 'equipos' }, con.map(m => h('li', { class: 'par', key: m.clave }, h('span', null, m.nombre), h('span', null, `Guarda ${guarda(m)}. ${m.estado === 'caida' ? 'No tiene conexión: lo hará al volver.' : seBorra({ ...m.limpieza, equipos: 1 }, true)}`))))], responde(true, 'Guardado'), responde(false, 'Se queda como estaba'));
  }

  // Mientras espera a que alguien lo decida, el campo enseña los días que valen ahora.
  const pide = i => Number(vivo.foto.ajustes[LIMPIA[i]]);
  const enUso = i => Math.max(pide(i), ...vivo.foto.equipos.map(m => m.limpieza?.pide ? m.limpieza.usa[i] : 0));
  const pedido = i => s.borra?.k !== LIMPIA[i] && enUso(i) > pide(i) && h('p', { class: 'todo seg', key: 'pedido' }, `Pedido: ${cuantos(pide(i), 'día', 'días')}, sin confirmar.`);

  const poner = si => intentar(async () => {
    s.aviso = si ? 'Poniéndolo…' : 'Quitándolo…';
    repintar();
    try {
      const r = await post('/hook', { si }), mal = r.filter(x => x.error);
      if (mal.length) throw new Error(mal.map(x => `${x.equipo}: ${x.error}`).join('. '));
      dicho('claude', si ? 'Aviso puesto' : 'Aviso quitado');
    } finally { s.aviso = ''; }
  }, sitio('claude'));

  function claude() {
    const ms = vivo.foto.equipos.filter(m => m.claude.carpetas), con = ms.filter(m => m.claude.con === m.claude.carpetas).length;
    const vivos = ms.filter(m => m.estado !== 'caida'), falta = vivos.some(m => m.claude.con < m.claude.carpetas), hay = vivos.some(m => m.claude.con);
    const carpetas = ms.reduce((n, m) => n + m.claude.carpetas, 0), puestas = ms.reduce((n, m) => n + m.claude.con, 0);
    const donde = !ms.length ? 'Ningún equipo conectado tiene Claude Code.' : `Está en ${con} de ${cuantos(ms.length, 'equipo', 'equipos')}${carpetas > ms.length ? `, en ${puestas} de sus ${carpetas} carpetas` : ''}.`;
    return ajuste('claude', 'Aviso en Claude Code', `Si un agente lanza tests por su cuenta, trun le dice cómo pedir turno. ${donde}`, () => [falta && boton(s.aviso || (ms.length > 1 ? 'Poner en todos' : 'Ponerlo'), () => poner(true), '', { key: 'pon' }), hay && boton(!falta && s.aviso || (ms.length > 1 ? 'Quitar de todos' : 'Quitarlo'), () => poner(false), '', { key: 'quita' })]);
  }

  const elegir = (id, ops, ahora, k) => h('select', { id, valor: ahora, onchange: e => guardar(id, { [k]: e.target.value }) }, ops.map(([v, t]) => h('option', { value: v, key: v }, t)));
  const grupo = (id, t, ...xs) => h('section', { 'aria-labelledby': id, key: id }, h('h2', { id }, t), xs);

  return {
    titulo: () => 'Ajustes',
    clase: 'ajustes',
    cambia: ev => ev === 'conexion' && vivo.conecta && !s.texto && textos(),
    ver() {
      const f = vivo.foto, a = puesto(), vez = [...new Set([2, 3, ...(a.vez > 1 ? [a.vez] : [])])].map(n => [String(n), `${n} por repo`]);
      return [
        titular('Ajustes.', f.equipos.length > 1 ? 'Valen para todos tus equipos.' : 'Valdrán para todos tus equipos.', h('span', { class: 'seg' }, s.guardado?.id === 'arriba' && s.guardado.t)),
        dichoMal(sitio('arriba')),
        f.config && h('section', { class: 'caja', role: 'status', key: 'config' }, h('h2', { class: 'menor' }, 'config.toml tiene un error'), h('p', { class: 'mono' }, f.config), h('p', { class: 'nota' }, 'Siguen los ajustes que había. Corrígelo y se aplicará solo.')),
        pendiente(),
        grupo('g1', 'Cuándo entra un trabajo',
          ajuste('alto', 'Un equipo deja de recibir', 'Cuando su CPU pasa de aquí, contando lo que haces tú.', deslizador('alto', 0, Math.min(50, a.cpu[0]), 100)),
          ajuste('bajo', 'Vuelve a recibir', 'Cuando baja de aquí.', deslizador('bajo', 1, Math.min(30, a.cpu[1]), 100)),
          ajuste('con', 'A la vez, en un mismo equipo', 'Uno por repo evita que dos tests choquen en la misma base de datos.', elegir('con', [['"repo"', 'Uno por repo'], ['"worktree"', 'Uno por worktree'], ...vez], a.vez === 1 ? '"repo"' : JSON.stringify(a.vez), 'a_la_vez')),
          ajuste('sep', 'Pausa entre dos trabajos', 'Da tiempo a ver cuánto gasta el primero.', campo('sep', 's', Number(a.pausa_s), segundos, v => guardar('sep', { pausa_s: String(v) })))),
        grupo('g2', 'Mientras usas el equipo', ajuste('pri', 'Que no se note', 'Los trabajos ceden el paso a lo que estés haciendo.', elegir('pri', [['auto', 'Automático'], ['discreto', 'Siempre lo más discreto'], ['potencia', 'A toda potencia']], a.ceder, 'ceder'))),
        grupo('g3', 'Agentes', claude(), ajuste('otros', 'Otros agentes', 'Un texto corto para pegar en tu AGENTS.md.', () => s.texto && copiar(s.texto, 'Copiar el texto'))),
        grupo('g4', 'Limpieza',
          ajuste('log', 'Salida de los trabajos', 'Después se borra sola. El historial se queda.', campo('log', 'días', enUso(0), dias, v => limpiar('dias_salidas', v)), [pedido(0), bajada('dias_salidas')]),
          ajuste('cop', 'Copias de tu código', 'Las que no se usan se borran de los otros equipos.', campo('cop', 'días', enUso(1), dias, v => limpiar('dias_copias', v)), [pedido(1), bajada('dias_copias')])),
        grupo('g5', 'Este navegador', ajuste('sesion', 'Sesión del panel', 'Dura 30 días. Para volver a entrar, ejecuta trun panel.', () => boton('Cerrar la sesión', () => intentar(async () => { await api('/session', 'DELETE'); salir(); }, sitio('sesion'))))),
      ];
    },
  };
}
