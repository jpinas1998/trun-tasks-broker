// El SharedWorker: una conexión con trun para todas las pestañas del panel.
import { Conexion } from '/conexion.js';

const pestanas = new Set();
const sigue = new Map(); // salida en directo → la pestaña que la mira

const conexion = new Conexion((evento, dato) => {
  if (evento === 'job.output') {
    sigue.get(dato.n)?.postMessage({ evento, dato });
    if (dato.termina || dato.falla) sigue.delete(dato.n);
    return;
  }
  for (const p of pestanas) p.postMessage({ evento, dato });
});

onconnect = e => {
  const p = e.ports[0];
  p.onmessage = ({ data: m }) => {
    if (m.llave) {
      pestanas.add(p);
      if (conexion.llave === m.llave) for (const [evento, dato] of conexion.guardado) p.postMessage({ evento, dato });
      conexion.abrir(m.llave);
    }
    if (m.sigue) {
      sigue.set(m.sigue.n, p);
      conexion.pedir('follow', m.sigue).then(bien => bien || p.postMessage({ evento: 'job.output', dato: { n: m.sigue.n, falla: true } }));
    }
    if (m.deja && sigue.delete(m.deja)) conexion.pedir('unfollow', { n: m.deja });
    if (m.adios) {
      for (const [n, q] of sigue) if (q === p) { sigue.delete(n); conexion.pedir('unfollow', { n }); }
      pestanas.delete(p);
      if (pestanas.size === 0) conexion.cerrar();
    }
  };
  p.start();
};
