// The connection with trun (R-17). A SharedWorker carries it, one for all the tabs: the browser
// opens at most six at once to the same address. Where there is no SharedWorker, each tab
// carries its own with this same code.

const BETWEEN = 2000; // between two attempts
const SILENCE = 40000; // trun gives signs every 15 s: if it is silent for longer, it has been lost

export class Connection {
  constructor(emit) {
    this.emit = emit; // (event, data)
    this.token = null;
    this.id = null;
    this.cuts = null;
    this.stored = new Map(); // the latest of what a newcomer needs
  }

  open(token) {
    if (token === this.token && this.cuts) return;
    this.close();
    this.token = token;
    this.goOn();
  }

  close() {
    this.cuts?.abort();
    this.cuts = null;
    this.id = null;
    this.stored.clear();
  }

  async goOn() {
    const cuts = this.cuts = new AbortController();
    while (!cuts.signal.aborted) {
      let reason = 'no_trun';
      const attempt = new AbortController();
      const stop = () => attempt.abort();
      cuts.signal.addEventListener('abort', stop);
      let watchdog = setTimeout(stop, SILENCE);
      try {
        const q = await fetch('/', { signal: attempt.signal }); // if trun is stopped, another may have its port
        if (!(await q.text()).includes('data-version=')) throw new Error('it is not trun');
        const r = await fetch('/api/events', { headers: { 'X-Trun-Session': this.token }, signal: attempt.signal });
        if (r.status === 401) reason = 'no_session';
        if (r.ok) {
          await this.read(r.body, () => { clearTimeout(watchdog); watchdog = setTimeout(stop, SILENCE); });
          const s = await fetch('/api/session', { headers: { 'X-Trun-Session': this.token } }).catch(() => null);
          if (s?.status === 401) reason = 'no_session';
        }
      } catch { /* cut off: it is tried again */ }
      clearTimeout(watchdog);
      cuts.signal.removeEventListener('abort', stop);
      if (cuts.signal.aborted) return;
      this.id = null;
      this.tell('connection', { up: false, reason });
      if (reason === 'no_session') {
        this.cuts = null;
        return;
      }
      await new Promise(f => setTimeout(f, BETWEEN));
    }
  }

  async read(body, arrives) {
    const reader = body.pipeThrough(new TextDecoderStream()).getReader();
    let rest = '';
    for (;;) {
      const { value, done } = await reader.read();
      if (done) return;
      arrives();
      const parts = (rest + value).split('\n\n');
      rest = parts.pop();
      for (const p of parts) {
        const m = /^event: (.+)\ndata: ([^]*)$/.exec(p);
        if (!m) continue;
        const data = JSON.parse(m[2]);
        if (m[1] === 'hello') {
          this.id = data.connection;
          this.tell('connection', { up: true });
        } else this.tell(m[1], data);
      }
    }
  }

  tell(event, data) {
    if (event === 'connection' || event === 'state' || event === 'link.update') this.stored.set(event, data);
    this.emit(event, data);
  }

  async ask(what, body) {
    if (!this.id) return false;
    const r = await fetch(`/api/events/${this.id}/${what}`, { method: 'POST', headers: { 'X-Trun-Session': this.token, 'Content-Type': 'application/json' }, body: JSON.stringify(body) }).catch(() => null);
    return !!r?.ok;
  }
}
