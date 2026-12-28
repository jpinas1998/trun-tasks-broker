// Un trabajo: cómo acabó, qué falla, la salida, el recorrido y el comando (R-8 y R-9).
import { h, vivo, api, post, boton, titular, seccion, cuadro, color, quien, queHace, dura, lleva, hora, fecha, esHoy, mayus, punto, nombreDe, equipo, copiar, intentar, dichoMal, repintar, ir, cuantos, conOrdenes, cancelar, cancelando, enfoca } from '/base.js';
import { Salida } from '/salida.js';

const vacia = t => !t || t.startsWith('0001');
const duro = t => new Date(t.t_fin) - new Date(t.t_inicio);
const tardo = ms => ms < 100 ? 'menos de 0,1 s' : dura(ms);
const tests = n => n === 1 ? '1 test' : `${n} tests`;

// espera explica por qué un trabajo sigue en la cola, con nombres y no con números (0003, R-7).
export function espera(motivo, de) {
  if (!motivo) return 'Va a salir';
  const de1 = n => { const t = vivo.foto?.trabajos.find(t => t.de === de && t.id === Number(n)); return t ? `Espera a ${quien(t)}` : 'Espera a otro trabajo'; };
  let m;
  if (m = /#(\d+)/.exec(motivo)) return de1(m[1]);
  if (m = /^otro trabajo .* en (.+)$/.exec(motivo)) return `Espera a otro trabajo en ${m[1]}`;
  if (m = /^sin núcleos libres en (.+) \(/.exec(motivo)) return `Sin núcleos libres en ${m[1]}`;
  if (m = /^CPU frenada en (.+) \((.+)\)$/.exec(motivo)) return `La CPU de ${m[1]} está al ${m[2]}`;
  if (m = /^pide sitio a (.+)$/.exec(motivo)) return `Va a ${m[1]}`;
  if (motivo.startsWith('separación')) return 'Va a salir';
  if (motivo.startsWith('espera a ')) return mayus(motivo.replace(/ \([^)]*\)/g, ''));
  return mayus(motivo);
}

// acaba dice en pocas palabras cómo terminó, para las listas.
export function acaba(t) {
  const r = t.tests;
  if (vacia(t.t_inicio)) return 'No empezó';
  if (t.estado === 'cancelado') return 'Cancelado';
  if (t.estado === 'timeout') return 'Agotó su tiempo';
  if (t.estado === 'cortado') return 'Se cortó';
  if (r && r.aprobados + r.fallidos === 0) return 'Ningún test';
  if (r?.fallidos) return `${r.fallidos === 1 ? 'Falla 1' : `Fallan ${r.fallidos}`} de ${r.aprobados + r.fallidos}`;
  if (t.estado !== 'ok') return `Código ${t.exit_code ?? '?'}`;
  return r ? `${r.aprobados === 1 ? 'Pasa' : 'Pasan'} ${r.aprobados}` : 'Correcto';
}

const omite = n => n === 1 ? 'se omite 1' : `se omiten ${n}`;

// plazo dice cuándo se paró: «a los 10 minutos».
function plazo(s) {
  s = Number(s);
  for (const [n, uno, varios] of [[3600, 'a la hora', 'a las # horas'], [60, 'al minuto', 'a los # minutos'], [1, 'al segundo', 'a los # segundos']]) {
    if (s === n) return uno;
    if (s % n === 0 && (n > 1 || s < 120)) return varios.replace('#', s / n);
  }
  return `a los ${dura(s * 1000)}`;
}

// titulo son las dos frases de arriba.
function frases(t) {
  const donde = t.maquina || nombreDe(t.maquina_clave, 'ese equipo'), r = t.tests, llevaba = () => `Llevaba ${dura(duro(t))}.`;
  if (vacia(t.t_inicio)) {
    const m = t.recorrido?.find(e => e.fase === 'espera')?.texto;
    const por = m && espera(m, t.de), q = por?.startsWith('Espera') ? por.replace('Espera', 'Esperaba') : por && `Esperaba: ${por[0].toLowerCase()}${por.slice(1)}`;
    return ['No llegó a empezar.', punto(q) || (t.exit_code === 127 ? 'No se encuentra ese programa.' : 'Se quitó de la cola.')];
  }
  switch (t.estado) {
    case 'cancelado': return [t.cancelado_desde ? `Cancelado desde ${t.cancelado_desde}.` : 'Cancelado.', llevaba()];
    case 'timeout': return [`Se paró ${plazo(t.maximo || Math.max(1, Math.round(duro(t) / 1000)))}.`, 'Es el máximo que puso quien lo lanzó, con --timeout.'];
    case 'cortado': return [`Se cortó la conexión con ${t.relanzado_de || donde}.`, t.repetible ? 'Dos veces, y no podía seguir en otro equipo.' : 'No se sabe si acabó, y un script no se repite solo.'];
  }
  if (r && r.aprobados + r.fallidos === 0) return ['No se ejecutó ningún test.', r.omitidos ? `${mayus(omite(r.omitidos))}. Revisa el filtro o la ruta.` : 'Revisa el filtro o la ruta.'];
  if (r?.fallidos) return [`${r.fallidos === 1 ? 'Falla' : 'Fallan'} ${tests(r.fallidos)}.`, `${r.aprobados === 0 ? 'No pasa ninguno' : r.aprobados === 1 ? 'Pasa 1' : `Pasan ${r.aprobados}`}${r.omitidos ? ` y ${omite(r.omitidos)}` : ''}.`];
  if (t.estado !== 'ok') return [`Falló con el código ${t.exit_code ?? '?'}.`, r ? `${r.aprobados === 1 ? 'Pasa' : 'Pasan'} ${tests(r.aprobados)}, pero el comando no acabó bien.` : ''];
  if (r) return [`${r.aprobados === 1 ? 'Pasa' : 'Pasan'} ${tests(r.aprobados)}.`, r.omitidos ? `${mayus(omite(r.omitidos))}.` : ''];
  return [`Terminó bien en ${tardo(duro(t))}.`, ''];
}

function vivas(t, v) {
  if (t.estado === 'en_cola') return [punto(espera(t.motivo, t.de)), t.posicion ? `Es el ${t.posicion}.º de la cola.` : ''];
  const n = nombreDe(v?.equipo || t.maquina_clave, t.maquina);
  const estado = v?.estado || t.estado;
  if (estado === 'copiando') return [`Copiando el código a ${n}.`, ''];
  if (estado === 'instalando') return [`Instalando dependencias en ${n}.`, 'Solo hace falta cuando cambian.'];
  return [`Lleva ${lleva(Date.now() - new Date(v?.inicio || t.t_inicio))} en ${n}.`, ''];
}

const agente = t => /^agente?: (.+)$/.exec(t.origen)?.[1];
function pidio(t) {
  const desde = nombreDe(t.de, 'un equipo que ya no está');
  if (agente(t)) return `Lo pidió ${agente(t)} desde ${desde}`;
  return t.origen === 'panel' ? `Se relanzó desde el panel, en ${desde}` : `Se lanzó en el terminal de ${desde}`;
}

// comoFue dice dónde corrió y cuándo acabó. Uno que se paró o se cortó no lo «hizo» nadie.
function comoFue(t) {
  const cuando = `${esHoy(t.t_fin) ? '' : `el ${fecha(t.t_fin)} `}a las ${hora(t.t_fin)}.`;
  if (t.estado !== 'ok' && t.estado !== 'fallido') return `. Corría en ${t.maquina || 'ese equipo'} y se ${t.estado === 'cortado' ? 'cortó' : 'paró'} ${cuando}`;
  return `${t.maquina_clave && t.maquina_clave === t.de ? ', que lo hizo' : ` y lo hizo ${t.maquina || 'ese equipo'}`} en ${tardo(duro(t))}. Acabó ${cuando}`;
}

function recorrido(t, v) {
  const rs = t.recorrido || [], varios = new Set(rs.map(e => e.equipo).filter(Boolean)).size > 1;
  const sinPunto = n => typeof n === 'string' && !/[.!?…] /.test(n) ? n.replace(/\.$/, '') : n; // una frase sola va sin él
  const uno = (que, ms, nota, key) => h('li', { key }, h('span', null, h('span', null, que), h('span', null, ms != null && ms >= 0 ? dura(ms) : '')), nota && h('span', null, sinPunto(nota)));
  if (!rs.length) { // en marcha: todavía no lo ha contado
    const ini = v?.inicio || t.t_inicio, empezo = !vacia(ini);
    return [uno('En cola', (empezo ? new Date(ini) : Date.now()) - new Date(t.t_encolado), !empezo && punto(espera(t.motivo, t.de))),
      t.maquina && uno(`Dado a ${t.maquina}`, null, t.nucleos_concedidos && `Con ${cuantos(t.nucleos_concedidos, 'núcleo', 'núcleos')}`)];
  }
  const de = e => varios && e.equipo ? ` en ${e.equipo}` : '';
  const dicho = e => e.texto && rs.some(x => x !== e && x.texto?.includes(e.texto)); // no se dice dos veces
  return [...rs.map((e, i) => {
    const nota = e.texto && punto(mayus(e.texto));
    switch (e.fase) {
      case 'espera': return uno('En cola', e.ms, e.texto && punto(espera(e.texto, t.de)), i);
      case 'dado': return uno(`Dado a ${e.equipo}`, null, !dicho(e) && nota, i);
      case 'copia': return uno(e.texto ? `No se pudo copiar el código a ${e.equipo}` : 'Código copiado' + (varios ? ` a ${e.equipo}` : ''), e.ms, nota || 'Tu rama no se toca.', i);
      case 'dependencias': return uno('Dependencias' + de(e), e.ms, 'Instaladas: habían cambiado.', i);
      case 'ejecucion': return uno('Ejecutado' + de(e), e.ms, i === rs.findLastIndex(x => x.fase === 'ejecucion') && t.nucleos_concedidos ? `Con ${cuantos(t.nucleos_concedidos, 'núcleo', 'núcleos')}` : /^exit [1-9]/.test(e.texto) && `Salió con el código ${e.texto.slice(5)}.`, i);
      case 'corte': return uno(`Se cortó la conexión con ${e.equipo}`, e.ms, '', i);
      case 'falta': return uno(`No pudo en ${e.equipo}`, e.ms, nota, i);
    }
    return h('li', { key: i, class: 'apunte' }, h('p', null, conOrdenes(punto(e.texto))));
  }), agente(t) && !vacia(t.t_inicio) && uno(`Devuelto a ${agente(t)}`, null, t.tests?.fallidos ? 'Con los fallos' : '', 'fin')];
}

// vuelta empieza por el equipo que no pudo, si lo dice: su nombre no lleva mayúscula.
const vuelta = s => vivo.foto.equipos.some(m => s.startsWith(m.nombre + ': ')) ? `En ${s}` : mayus(s);
const SIN = {
  borrada: () => 'La salida se borró por la limpieza.',
  sin_conexion: t => `La salida está en ${nombreDe(t.de)}, sin conexión.`,
  no_esta: () => 'La salida estaba en un equipo que ya no está vinculado.',
};

export function trabajo(clave, id) {
  id = Number(id);
  const s = { t: null, error: '', falta: '', esta: false, sin: false, confirma: '', relanza: '' };
  const sal = new Salida(clave, id);
  const base = `/jobs/${encodeURIComponent(clave)}/${id}`;
  let visto = '', estaba = equipo(clave)?.estado, abierto = true, pidiendo = false, otra = false;
  const enFoto = () => vivo.foto?.trabajos.find(t => t.de === clave && t.id === id);

  async function traer() {
    if (pidiendo) { otra = true; return; }
    pidiendo = true;
    try {
      const antes = s.t, t = await api(base);
      if (!abierto) return;
      const volvio = s.sin;
      s.t = t;
      s.falta = '';
      s.sin = false;
      const corre = t.vivo && t.estado !== 'en_cola';
      if (antes?.vivo && !t.vivo) s.confirma = ''; // ya no hay nada que cancelar
      if (t.sin_salida) return;
      if (!antes || volvio || antes.sin_salida || sal.hay === null || corre && sal.entera) sal.cargar(corre);
      else if (!t.vivo) sal.acaba();
    } catch (e) {
      if (e.codigo === 'sin_conexion') s.sin = true;
      else if (!s.t || e.codigo === 'no_esta') { s.falta = e.message; s.esta = e.codigo !== 'no_esta'; }
    } finally {
      pidiendo = false;
      if (otra && abierto) { otra = false; traer(); }
      repintar();
    }
  }
  traer();

  const parar = () => { s.confirma = ''; enfoca('cancela'); cancelar(clave, id, s); };
  const no = b => boton('No', () => { s.confirma = ''; enfoca(b); repintar(); }, '', { key: 'no' });
  const relanzar = () => intentar(async () => {
    s.confirma = '';
    s.relanza = 'Relanzando';
    try {
      const n = await post(base + '/rerun');
      ir(`/trabajos/${n.equipo}/${n.id}`);
    } finally { s.relanza = ''; }
  }, s);

  function botones(t) {
    const r = [];
    if (s.sin) return r; // hasta que vuelva no se le puede pedir nada
    if (!t.sin_salida && sal.hay) r.push(boton('Descargar la salida', () => sal.bajar(s), '', { key: 'baja' }));
    if (t.vivo) {
      const va = cancelando(clave, id);
      if (!s.confirma) r.push(boton(va ? 'Cancelando…' : 'Cancelar', () => { if (va) return; s.confirma = 'cancelar'; repintar(); }, 'principal', { key: 'cancela', id: 'cancela', 'aria-disabled': va ? 'true' : null }));
      else r.push(boton('Cancelar el trabajo', parar, 'peligro', { key: 'para', alCrear: el => queueMicrotask(() => el.focus()) }), no('cancela'));
    } else if (s.confirma) {
      r.push(boton('Relanzarlo', relanzar, 'principal', { key: 'repite', alCrear: el => queueMicrotask(() => el.focus()) }), no('relanza'));
    } else {
      const impide = t.sin_relanzar || (!vivo.conecta && 'trun no responde.');
      r.push(boton(s.relanza || 'Relanzar', () => {
        if (impide || s.relanza) return;
        if (t.repetible) return relanzar();
        s.confirma = 'relanzar';
        repintar();
      }, 'principal', { key: 'relanza', id: 'relanza', 'aria-disabled': impide || s.relanza ? 'true' : null, 'aria-describedby': impide ? 'porque' : null }));
    }
    return r;
  }

  return {
    clase: 'ancha',
    titulo: () => s.t ? `${frases2(s.t, enFoto())[0].replace(/\.$/, '')} · ${quien(s.t)}` : 'Un trabajo',
    late: () => s.t?.vivo,
    cierra() { abierto = false; sal.cerrar(); },
    cambia(ev) {
      if (ev === 'conexion' && vivo.conecta) {
        if (!sal.entera) sal.otraVez(0);
        return traer();
      }
      if (ev !== 'estado' || !s.t && !s.falta && !s.sin) return;
      const v = JSON.stringify(enFoto() || null), e = equipo(clave)?.estado;
      if (v !== visto && (s.t?.vivo || v !== 'null') || s.t?.vivo && v === 'null' || e !== estaba) traer(); // si su equipo se va o vuelve, cambia lo que se puede hacer
      visto = v;
      estaba = e;
    },
    ver() {
      const t = s.t, v = enFoto();
      const lejos = [`No hay conexión con ${nombreDe(clave, 'su equipo')}.`, t ? 'No se sabe cómo sigue este trabajo.' : 'Este trabajo se lanzó allí. Se verá cuando vuelva.'];
      if (!t && s.sin) return [titular(...lejos), h('div', { class: 'pie' }, h('a', { href: '/historial', class: 'boton principal' }, 'Ver el historial'))];
      if (!t && s.esta && !vivo.conecta) return [titular('Ahora no se puede ver.', 'Se verá en cuanto vuelva trun.')];
      if (!t) return s.falta ? [titular(s.esta ? 'Ahora no se puede ver.' : 'Ese trabajo no está.', punto(mayus(s.falta))), h('div', { class: 'pie' }, h('a', { href: '/historial', class: 'boton principal' }, 'Ver el historial'))] : [titular(' ')];
      const [a, b] = s.sin ? lejos : frases2(t, v), fallos = t.tests?.fallos || [], corre = t.vivo && t.estado !== 'en_cola' && !s.sin;
      sal.marcar(fallos);
      const hecho = !t.vivo && !vacia(t.t_inicio);
      const cola = t.mal && !fallos.length && t.estado === 'fallido' && sal.hay && sal.total > 25 ? sal.final(20) : []; // si es corta, ya se ve entera
      const quedan = (t.tests?.fallidos || 0) - fallos.length;
      const porque = !t.vivo && t.sin_relanzar;
      const pedido = [t.cmd_original, t.cmd_final];
      return [
        titular(a, b, botones(t)),
        h('div', { class: 'presenta', key: 'presenta' }, cuadro(color(t)), h('div', { class: 'notas' },
          h('p', null, h('b', null, t.suelto ? `${t.repo}, ${queHace(t)}.` : `${queHace(t)} en ${quien(t)}.`), ' ', pidio(t), hecho ? comoFue(t) : '.'),
          t.relanzado_de && t.estado !== 'cortado' && h('p', null, `Se cortó la conexión con ${t.relanzado_de} y trun lo relanzó en ${t.maquina}.`),
          t.repetido && h('p', null, `Antes corrió en ${t.repetido}, y se repitió en ${t.maquina} para comprobarlo. Vale lo de ${t.maquina}.`),
          t.vuelta_a_local && !t.relanzado_de && h('p', null, 'Corrió donde se lanzó. ', conOrdenes(punto(vuelta(t.vuelta_a_local)))),
          s.confirma && !t.vivo && h('p', { class: 'fuerte', role: 'status' }, 'Es un script: relanzarlo repite lo que haga.'),
          porque && h('p', { id: 'porque' }, `No se puede relanzar. ${punto(porque)}`),
          dichoMal(s))),
        h('div', { class: 'columnas', key: 'cuerpo' },
          h('div', { class: 'grande pila' },
            fallos.length > 0 && seccion('fa', 'Qué falla', [h('ul', { class: 'lista fallos' }, fallos.map((f, i) => {
              const sitio = f.fichero + (f.linea ? `:${f.linea}` : '');
              return h('li', { key: i }, h('span', null, h('span', { class: 'fuerte' }, f.test || f.fichero), f.mensaje && h('span', { class: 'mono' }, f.mensaje), h('span', { class: 'seg' }, sitio)), copiar(sitio, 'Copiar la ruta'));
            })), quedan > 0 && h('p', { class: 'nota' }, `Y ${quedan} más, en la salida.`)]),
            cola.length > 0 && seccion('fin', 'Cómo acabó', h('pre', { class: 'salida', tabindex: '0', 'aria-label': 'Final de la salida' }, cola.join('\n'))),
            t.vivo && t.estado === 'en_cola' && !sal.hay && seccion('sa', 'Salida', h('p', { class: 'nota' }, 'Saldrá aquí en cuanto empiece.')),
            !t.sin_salida && sal.hay !== null && (corre || !t.vivo || sal.hay) && seccion('sa', (sal.vivo || corre) && !s.sin ? ['Salida ', h('span', { class: 'vive' }, cuadro(color(t), 'chico late'), 'en directo')] : 'Salida', sal.ver(), sal.hay && sal.buscador()),
            SIN[t.sin_salida] && !(t.vivo && t.sin_salida !== 'sin_conexion') && seccion('sa', 'Salida', h('p', { class: 'nota' }, SIN[t.sin_salida](t)))),
          h('aside', { class: 'chica pila' },
            seccion('rec', 'Recorrido', h('ol', { class: 'lista recorrido' }, recorrido(t, v))),
            seccion('com', 'Comando', h('div', { class: 'comando' }, h('div', null, h('p', { class: 'seg' }, agente(t) ? 'Lo que pidió el agente' : 'Lo que se pidió'), h('code', { class: 'mono' }, pedido[0])),
              pedido[1] && pedido[1] !== pedido[0] && h('div', null, h('p', { class: 'seg' }, corre ? 'Lo que se ejecuta' : 'Lo que se ejecutó'), h('code', { class: 'mono' }, pedido[1])))))),
      ];
    },
  };
}
const frases2 = (t, v) => t.vivo ? vivas(t, v) : frases(t);
