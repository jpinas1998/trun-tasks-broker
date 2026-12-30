// The output of a job: the end, what is being written and the search (R-8 and R-22). It goes
// apart from `paint`: it is thousands of lines, and live they change several times a second.
import { h, api, live, repaint, wentWrong, attempt, post, button, thousands } from '/base.js';
import { listen } from '/app.js';

const MAX = 5000;
const BAD = /^(?:FAILED|ERROR|FAIL|E  +)\b|^E   |^\s*(?:✖|✗|×|●)\s|^[.sxX]*[FE][.FEsxX]*\s*\[\s*\d+%\]$|^\w*(?:Error|Exception)\b.*:/;

export class Output {
  constructor(key, id) {
    this.key = key;
    this.id = id;
    this.error = '';
    this.present = null; // whether there is one; null, not known yet
    this.pre = null;
    this.lines = [];
    this.rest = null;
    this.live = false; // it is arriving
    this.whole = false; // nothing is left to arrive
    this.query = '';
    this.found = null;
    this.places = [];
    this.asked = 0;
  }

  async load(live) {
    const n = ++this.asked;
    this.wants = live;
    this.whole = false;
    clearTimeout(this.later);
    this.unlisten?.();
    this.unlisten = null;
    try {
      const s = await api(`/jobs/${encodeURIComponent(this.key)}/${this.id}/log`);
      if (n !== this.asked) return;
      this.lines = s.text === '' && s.lines === 0 ? [] : s.text.split('\n');
      this.total = s.lines;
      let since = s.bytes;
      if (live && s.partial) { // the last one is unfinished: let it arrive whole
        this.lines.pop();
        this.total--;
        since -= s.partial;
      }
      this.present = true;
      this.live = live;
      this.whole = !live;
      this.error = '';
      this.pour();
      if (live) this.unlisten = listen(this.key, this.id, since, t => this.arrives(t));
    } catch (e) {
      if (n !== this.asked) return;
      const nothing = e.code === 'deleted' || e.code === 'not_there';
      if (nothing || !this.present) { // if something was already seen, it stays while it is asked for again
        this.present = false;
        this.error = nothing ? '' : e.message;
      }
      if (!nothing) this.again(2000);
    }
    repaint();
  }

  // again asks for it once more, whole. Without a connection with trun it does not: on coming
  // back, this is called.
  again(ms) {
    clearTimeout(this.later);
    if (this.asked && !this.closed && live.connected) this.later = setTimeout(() => this.load(this.wants), ms);
  }

  // ends: the job has finished. Normally the last part arrives by itself; if not, it is asked for.
  ends() {
    if (this.whole) return;
    this.wants = false;
    this.again(this.present ? 1000 : 0);
  }

  close() {
    this.closed = true;
    this.asked++;
    clearTimeout(this.later);
    this.unlisten?.();
  }

  arrives(t) {
    if (t.fails) { // it was cut off
      this.unlisten?.();
      this.unlisten = null;
      return this.again(1000);
    }
    const atBottom = this.pre && this.pre.scrollHeight - this.pre.scrollTop - this.pre.clientHeight < 40;
    const fresh = t.lines ? t.text.split('\n') : [];
    this.total += (t.skips || 0) + fresh.length;
    this.rest?.remove();
    if (t.skips) fresh.unshift(`… ${thousands(t.skips)} lines that go too fast: they are in the download`);
    this.lines.push(...fresh);
    const surplus = this.lines.length - MAX;
    if (surplus > 0) this.lines.splice(0, surplus);
    if (this.pre) {
      const f = document.createDocumentFragment();
      for (const l of fresh.slice(-MAX)) f.append(this.line(l));
      this.rest = t.rest ? this.line(t.rest) : null;
      if (this.rest) f.append(this.rest);
      this.pre.append(f);
      for (let i = this.pre.childNodes.length - (this.rest ? 1 : 0) - MAX; i > 0; i--) this.pre.firstChild.remove();
      if (atBottom) this.pre.scrollTop = this.pre.scrollHeight;
    }
    if (t.ends) {
      clearTimeout(this.later);
      this.live = false;
      this.whole = true;
      this.unlisten?.();
      this.unlisten = null;
    }
    repaint();
  }

  line(l) {
    const e = document.createElement('span');
    if (BAD.test(l) || this.places.some(x => l.includes(x))) e.className = 'r';
    e.textContent = l + '\n';
    return e;
  }

  pour() {
    if (!this.pre) return;
    const { scrollTop: y, scrollHeight, clientHeight } = this.pre, atBottom = scrollHeight - y - clientHeight < 40;
    const f = document.createDocumentFragment();
    for (const l of this.lines) f.append(this.line(l));
    this.rest = null;
    this.pre.replaceChildren(f);
    this.pre.scrollTop = atBottom ? this.pre.scrollHeight : y; // whoever is reading further up stays there
  }

  // mark paints red the lines that speak of a known failure.
  mark(failures) {
    const ls = failures.filter(f => f.line).map(f => `${f.file}:${f.line}`);
    if (ls.join() === this.places.join()) return;
    this.places = ls;
    this.pour();
  }

  last(n) { return this.lines.filter(l => l.trim()).slice(-n); }

  search(q) {
    this.query = q;
    clearTimeout(this.pause);
    if (!q.trim()) {
      this.found = null;
      return repaint();
    }
    this.pause = setTimeout(async () => {
      try {
        const x = await api(`/jobs/${encodeURIComponent(this.key)}/${this.id}/log?q=${encodeURIComponent(q)}`);
        if (this.query !== q) return;
        this.found = { q, ...x };
        this.error = '';
      } catch (e) { this.error = e.message; }
      repaint();
    }, 250);
  }

  download = place => attempt(async () => {
    const { path } = await post(`/jobs/${encodeURIComponent(this.key)}/${this.id}/download`);
    const a = document.createElement('a');
    a.href = path;
    a.download = '';
    document.body.append(a);
    a.click();
    a.remove();
  }, place);

  finder() {
    if (!this.lines.length && !this.query) return null;
    return h('label', null, h('span', { class: 'unseen' }, 'Search the output'),
      h('input', { type: 'search', class: 'search', placeholder: 'Search', value: this.query, oninput: e => this.search(e.target.value) }));
  }

  view() {
    const x = this.found;
    const missing = this.total - this.lines.length;
    return [wentWrong(this),
      x && h('p', { class: 'note', role: 'status', key: 'count' }, x.total === 0 ? 'It is not in any line.' : x.total === 1 ? 'It is in 1 line.' : `It is in ${thousands(x.total)} lines.` + (x.total > x.lines.length ? ` These are the first ${x.lines.length}.` : '')),
      x && x.total > 0 && h('pre', { class: 'output', tabindex: '0', key: 'found', 'aria-label': 'What was found' }, x.lines.map(l => [h('span', { class: 'num' }, l.line), ...highlight(l.text, x.q), '\n'])),
      !x && missing > 0 && h('p', { class: 'note', key: 'missing' }, `These are the last ${thousands(this.lines.length)} lines of ${thousands(this.total)}. `, button('Download it whole', () => this.download(this), 'plain')),
      !x && !this.lines.length && !this.rest && h('p', { class: 'note', key: 'nothing' }, this.live ? 'It has not written anything yet.' : 'It did not write anything.'),
      h('pre', { class: 'output', tabindex: '0', key: 'output', hidden: !!x || !this.lines.length && !this.rest, 'aria-label': 'Output of the job', onCreate: el => { this.pre = el; queueMicrotask(() => this.pour()); } })];
  }
}

function highlight(text, q) {
  const r = [], t = text.toLowerCase(), b = q.toLowerCase();
  if (t.length !== text.length) return [text]; // lower case moves the places
  let i = 0;
  for (let j; (j = t.indexOf(b, i)) >= 0; i = j + b.length) r.push(text.slice(i, j), h('mark', null, text.slice(j, j + b.length)));
  return [...r, text.slice(i)];
}
