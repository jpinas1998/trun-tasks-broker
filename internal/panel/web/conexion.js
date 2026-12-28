// La conexión con trun (R-17). La lleva un SharedWorker, una para todas las pestañas: el
// navegador abre como mucho seis a la vez con una misma dirección. Donde no hay
// SharedWorker, cada pestaña lleva la suya con este mismo código.

const ESPERA = 2000; // entre dos intentos
const CALLA = 40000; // trun da señales cada 15 s: si calla más, se ha perdido

export class Conexion {
  constructor(emitir) {
    this.emitir = emitir; // (evento, dato)
    this.llave = null;
    this.id = null;
    this.corta = null;
    this.guardado = new Map(); // lo último de lo que necesita quien llega
  }

  abrir(llave) {
    if (llave === this.llave && this.corta) return;
    this.cerrar();
    this.llave = llave;
    this.seguir();
  }

  cerrar() {
    this.corta?.abort();
    this.corta = null;
    this.id = null;
    this.guardado.clear();
  }

  async seguir() {
    const corta = this.corta = new AbortController();
    while (!corta.signal.aborted) {
      let motivo = 'sin_trun';
      const intento = new AbortController();
      const parar = () => intento.abort();
      corta.signal.addEventListener('abort', parar);
      let perro = setTimeout(parar, CALLA);
      try {
        const q = await fetch('/', { signal: intento.signal }); // si trun está parado, su puerto puede tenerlo otro
        if (!(await q.text()).includes('data-version=')) throw new Error('no es trun');
        const r = await fetch('/api/events', { headers: { 'X-Trun-Sesion': this.llave }, signal: intento.signal });
        if (r.status === 401) motivo = 'sin_sesion';
        if (r.ok) {
          await this.leer(r.body, () => { clearTimeout(perro); perro = setTimeout(parar, CALLA); });
          const s = await fetch('/api/session', { headers: { 'X-Trun-Sesion': this.llave } }).catch(() => null);
          if (s?.status === 401) motivo = 'sin_sesion';
        }
      } catch { /* cortada: se vuelve a intentar */ }
      clearTimeout(perro);
      corta.signal.removeEventListener('abort', parar);
      if (corta.signal.aborted) return;
      this.id = null;
      this.contar('conexion', { si: false, motivo });
      if (motivo === 'sin_sesion') {
        this.corta = null;
        return;
      }
      await new Promise(f => setTimeout(f, ESPERA));
    }
  }

  async leer(cuerpo, llega) {
    const lector = cuerpo.pipeThrough(new TextDecoderStream()).getReader();
    let resto = '';
    for (;;) {
      const { value, done } = await lector.read();
      if (done) return;
      llega();
      const partes = (resto + value).split('\n\n');
      resto = partes.pop();
      for (const p of partes) {
        const m = /^event: (.+)\ndata: ([^]*)$/.exec(p);
        if (!m) continue;
        const dato = JSON.parse(m[2]);
        if (m[1] === 'hello') {
          this.id = dato.conexion;
          this.contar('conexion', { si: true });
        } else this.contar(m[1], dato);
      }
    }
  }

  contar(evento, dato) {
    if (evento === 'conexion' || evento === 'estado' || evento === 'link.update') this.guardado.set(evento, dato);
    this.emitir(evento, dato);
  }

  async pedir(que, cuerpo) {
    if (!this.id) return false;
    const r = await fetch(`/api/events/${this.id}/${que}`, { method: 'POST', headers: { 'X-Trun-Sesion': this.llave, 'Content-Type': 'application/json' }, body: JSON.stringify(cuerpo) }).catch(() => null);
    return !!r?.ok;
  }
}
