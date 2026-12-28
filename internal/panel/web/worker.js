// The SharedWorker: one connection with trun for all the tabs of the panel.
import { Connection } from '/connection.js';

const tabs = new Set();
const follows = new Map(); // live output → the tab that watches it

const connection = new Connection((event, data) => {
  if (event === 'job.output') {
    follows.get(data.n)?.postMessage({ event, data });
    if (data.ends || data.fails) follows.delete(data.n);
    return;
  }
  for (const p of tabs) p.postMessage({ event, data });
});

onconnect = e => {
  const p = e.ports[0];
  p.onmessage = ({ data: m }) => {
    if (m.token) {
      tabs.add(p);
      if (connection.token === m.token) for (const [event, data] of connection.stored) p.postMessage({ event, data });
      connection.open(m.token);
    }
    if (m.follow) {
      follows.set(m.follow.n, p);
      connection.ask('follow', m.follow).then(good => good || p.postMessage({ event: 'job.output', data: { n: m.follow.n, fails: true } }));
    }
    if (m.unfollow && follows.delete(m.unfollow)) connection.ask('unfollow', { n: m.unfollow });
    if (m.bye) {
      for (const [n, q] of follows) if (q === p) { follows.delete(n); connection.ask('unfollow', { n }); }
      tabs.delete(p);
      if (tabs.size === 0) connection.close();
    }
  };
  p.start();
};
