// La salida de un trabajo: el final, lo que se va escribiendo y el buscador (R-8 y R-22).
// Va aparte de `pintar`: son miles de líneas, y en directo cambian varias veces por segundo.
import { h, api, vivo, repintar, dichoMal, intentar, post, boton } from '/base.js';
import { escuchar } from '/app.js';

const MAX = 5000;
const MALO = /^(?:FAILED|ERROR|FAIL|E  +)\b|^E   |^\s*(?:✖|✗|×|●)\s|^[.sxX]*[FE][.FEsxX]*\s*\[\s*\d+%\]$|^\w*(?:Error|Exception)\b.*:/;

export class Salida {
  constructor(clave, id) {
    this.clave = clave;
    this.id = id;
    this.error = '';
    this.hay = null; // { primera, lineas }
    this.pre = null;
    this.lineas = [];
    this.resto = null;
    this.vivo = false; // va llegando
    this.entera = false; // no falta nada por llegar
    this.busca = '';
    this.hallazgos = null;
    this.lugares = [];
    this.pide = 0;
  }

  async cargar(vivo) {
    const n = ++this.pide;
    this.quiere = vivo;
    this.entera = false;
    clearTimeout(this.luego);
    this.dejar?.();
    this.dejar = null;
    try {
      const s = await api(`/jobs/${encodeURIComponent(this.clave)}/${this.id}/log`);
      if (n !== this.pide) return;
      this.lineas = s.texto === '' && s.lineas === 0 ? [] : s.texto.split('\n');
      this.total = s.lineas;
      let desde = s.bytes;
      if (vivo && s.medias) { // la última está a medias: que llegue entera
        this.lineas.pop();
        this.total--;
        desde -= s.medias;
      }
      this.hay = true;
      this.vivo = vivo;
      this.entera = !vivo;
      this.error = '';
      this.volcar();
      if (vivo) this.dejar = escuchar(this.clave, this.id, desde, t => this.llega(t));
    } catch (e) {
      if (n !== this.pide) return;
      const nada = e.codigo === 'borrada' || e.codigo === 'no_esta';
      if (nada || !this.hay) { // si ya se veía algo, se queda mientras se vuelve a pedir
        this.hay = false;
        this.error = nada ? '' : e.message;
      }
      if (!nada) this.otraVez(2000);
    }
    repintar();
  }

  // otraVez la pide de nuevo, entera. Sin conexión con trun no: al volver, llaman aquí.
  otraVez(ms) {
    clearTimeout(this.luego);
    if (this.pide && !this.cerrada && vivo.conecta) this.luego = setTimeout(() => this.cargar(this.quiere), ms);
  }

  // acaba: el trabajo ha terminado. Lo normal es que lo último llegue solo; si no, se pide.
  acaba() {
    if (this.entera) return;
    this.quiere = false;
    this.otraVez(this.hay ? 1000 : 0);
  }

  cerrar() {
    this.cerrada = true;
    this.pide++;
    clearTimeout(this.luego);
    this.dejar?.();
  }

  llega(t) {
    if (t.falla) { // se cortó
      this.dejar?.();
      this.dejar = null;
      return this.otraVez(1000);
    }
    const abajo = this.pre && this.pre.scrollHeight - this.pre.scrollTop - this.pre.clientHeight < 40;
    const nuevas = t.lineas ? t.texto.split('\n') : [];
    this.total += (t.salta || 0) + nuevas.length;
    this.resto?.remove();
    if (t.salta) nuevas.unshift(`… ${t.salta.toLocaleString('es')} líneas que van demasiado deprisa: están en la descarga`);
    this.lineas.push(...nuevas);
    const sobran = this.lineas.length - MAX;
    if (sobran > 0) this.lineas.splice(0, sobran);
    if (this.pre) {
      const f = document.createDocumentFragment();
      for (const l of nuevas.slice(-MAX)) f.append(this.linea(l));
      this.resto = t.resto ? this.linea(t.resto) : null;
      if (this.resto) f.append(this.resto);
      this.pre.append(f);
      for (let i = this.pre.childNodes.length - (this.resto ? 1 : 0) - MAX; i > 0; i--) this.pre.firstChild.remove();
      if (abajo) this.pre.scrollTop = this.pre.scrollHeight;
    }
    if (t.termina) {
      clearTimeout(this.luego);
      this.vivo = false;
      this.entera = true;
      this.dejar?.();
      this.dejar = null;
    }
    repintar();
  }

  linea(l) {
    const e = document.createElement('span');
    if (MALO.test(l) || this.lugares.some(x => l.includes(x))) e.className = 'r';
    e.textContent = l + '\n';
    return e;
  }

  volcar() {
    if (!this.pre) return;
    const { scrollTop: y, scrollHeight, clientHeight } = this.pre, abajo = scrollHeight - y - clientHeight < 40;
    const f = document.createDocumentFragment();
    for (const l of this.lineas) f.append(this.linea(l));
    this.resto = null;
    this.pre.replaceChildren(f);
    this.pre.scrollTop = abajo ? this.pre.scrollHeight : y; // quien está leyendo más arriba, sigue ahí
  }

  // marcar pinta de rojo las líneas que hablan de un fallo conocido.
  marcar(fallos) {
    const ls = fallos.filter(f => f.linea).map(f => `${f.fichero}:${f.linea}`);
    if (ls.join() === this.lugares.join()) return;
    this.lugares = ls;
    this.volcar();
  }

  final(n) { return this.lineas.filter(l => l.trim()).slice(-n); }

  buscar(q) {
    this.busca = q;
    clearTimeout(this.espera);
    if (!q.trim()) {
      this.hallazgos = null;
      return repintar();
    }
    this.espera = setTimeout(async () => {
      try {
        const x = await api(`/jobs/${encodeURIComponent(this.clave)}/${this.id}/log?q=${encodeURIComponent(q)}`);
        if (this.busca !== q) return;
        this.hallazgos = { q, ...x };
        this.error = '';
      } catch (e) { this.error = e.message; }
      repintar();
    }, 250);
  }

  bajar = sitio => intentar(async () => {
    const { ruta } = await post(`/jobs/${encodeURIComponent(this.clave)}/${this.id}/download`);
    const a = document.createElement('a');
    a.href = ruta;
    a.download = '';
    document.body.append(a);
    a.click();
    a.remove();
  }, sitio);

  buscador() {
    if (!this.lineas.length && !this.busca) return null;
    return h('label', null, h('span', { class: 'oculto' }, 'Buscar en la salida'),
      h('input', { type: 'search', class: 'buscar', placeholder: 'Buscar', valor: this.busca, oninput: e => this.buscar(e.target.value) }));
  }

  ver() {
    const x = this.hallazgos;
    const faltan = this.total - this.lineas.length;
    return [dichoMal(this),
      x && h('p', { class: 'nota', role: 'status', key: 'cuantos' }, x.total === 0 ? 'No sale en ninguna línea.' : x.total === 1 ? 'Sale en 1 línea.' : `Sale en ${x.total.toLocaleString('es')} líneas.` + (x.total > x.lineas.length ? ` Estas son las ${x.lineas.length} primeras.` : '')),
      x && x.total > 0 && h('pre', { class: 'salida', tabindex: '0', key: 'hallazgos', 'aria-label': 'Lo encontrado' }, x.lineas.map(l => [h('span', { class: 'num' }, l.linea), ...resaltar(l.texto, x.q), '\n'])),
      !x && faltan > 0 && h('p', { class: 'nota', key: 'faltan' }, `Son las últimas ${this.lineas.length.toLocaleString('es')} líneas de ${this.total.toLocaleString('es')}. `, boton('Descárgala entera', () => this.bajar(this), 'texto')),
      !x && !this.lineas.length && !this.resto && h('p', { class: 'nota', key: 'nada' }, this.vivo ? 'Todavía no ha escrito nada.' : 'No escribió nada.'),
      h('pre', { class: 'salida', tabindex: '0', key: 'salida', hidden: !!x || !this.lineas.length && !this.resto, 'aria-label': 'Salida del trabajo', alCrear: el => { this.pre = el; queueMicrotask(() => this.volcar()); } })];
  }
}

function resaltar(texto, q) {
  const r = [], t = texto.toLowerCase(), b = q.toLowerCase();
  if (t.length !== texto.length) return [texto]; // al pasar a minúsculas cambian los sitios
  let i = 0;
  for (let j; (j = t.indexOf(b, i)) >= 0; i = j + b.length) r.push(texto.slice(i, j), h('mark', null, texto.slice(j, j + b.length)));
  return [...r, texto.slice(i)];
}
