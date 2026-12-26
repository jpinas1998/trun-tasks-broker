"""CA-02 y RNF-01: con 4 suites a la vez, la CPU no pasa del 90 % más de 5 s seguidos y su media queda bajo el 80 %.

    python3 e2e/ca02.py --trun dist/trun --pytest <venv>/bin/pytest --vitest <proyecto con vitest> --minutos 30

Lanza dos repos con `pytest -n auto` y dos con `vitest run` en bucle, con la configuración por defecto de trun y un
TRUN_HOME propio, y mide la CPU total cada segundo con iostat (macOS). El criterio formal son 30 minutos.
"""

import argparse
import os
import shutil
import statistics
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

QUEMAR_PY = """import pytest, time
@pytest.mark.parametrize('i', range(16))
def test_pesado(i):
    fin = time.time() + 0.8
    while time.time() < fin:
        sum(k * k for k in range(2000))
"""
QUEMAR_TS = """import { it, expect } from 'vitest'
it('pesado', () => { const f = Date.now() + 3000; let x = 0; while (Date.now() < f) x += Math.sqrt(x + 1); expect(x).toBeGreaterThan(0) })
"""


def main():
    p = argparse.ArgumentParser()
    p.add_argument('--trun', required=True)
    p.add_argument('--pytest', required=True)
    p.add_argument('--vitest', required=True)
    p.add_argument('--minutos', type=float, default=30)
    a = p.parse_args()
    trun, segundos = os.path.abspath(a.trun), int(a.minutos * 60)
    base = Path(tempfile.mkdtemp(prefix='ca02'))
    casa = tempfile.mkdtemp(prefix='trun', dir='/tmp')
    entorno = {k: v for k, v in os.environ.items() if not k.startswith('TRUN_')} | {'TRUN_HOME': casa}
    suites = []
    for i in range(2):
        d = base / f'py{i}'
        d.mkdir()
        (d / 'test_q.py').write_text(QUEMAR_PY)
        suites.append((d, [trun, '--quiet', os.path.abspath(a.pytest), '-q', '-n', 'auto', '-p', 'no:cacheprovider']))
        d = base / f'ts{i}'
        d.mkdir()
        (d / 'node_modules').symlink_to(Path(a.vitest).resolve() / 'node_modules')
        for k in range(6):
            (d / f'q{k}.test.ts').write_text(QUEMAR_TS)
        suites.append((d, [trun, '--quiet', str(d / 'node_modules/.bin/vitest'), 'run']))
    fin, codigos, cerrojo = time.time() + segundos, [], threading.Lock()

    def bucle(d, orden):
        while time.time() < fin:
            r = subprocess.run(orden, cwd=d, env=entorno, capture_output=True, text=True)
            with cerrojo:
                codigos.append(r.returncode)
                if r.returncode:
                    print(r.stdout[-800:], r.stderr[-800:], file=sys.stderr)

    hilos = [threading.Thread(target=bucle, args=s) for s in suites]
    for h in hilos:
        h.start()
    lineas = subprocess.run(['iostat', '-n', '0', '-w', '1', '-c', str(segundos + 1)], capture_output=True, text=True).stdout.splitlines()
    for h in hilos:
        h.join()
    # La primera medida de iostat es la media desde el arranque del equipo.
    cpu = [100 - int(x.split()[2]) for x in lineas if x.split() and x.split()[0].isdigit()][1:]
    racha = peor = 0
    for c in cpu:
        racha = racha + 1 if c > 90 else 0
        peor = max(peor, racha)
    media = statistics.mean(cpu)
    print(subprocess.run([trun, 'stats'], env=entorno, capture_output=True, text=True).stdout)
    print(f'{len(cpu)} s medidos · CPU media {media:.0f} % · máxima {max(cpu)} % · peor racha por encima del 90 %: {peor} s')
    print(f'{len(codigos)} trabajos, {sum(1 for c in codigos if c)} con exit distinto de 0')
    subprocess.run([trun, 'pause'], env=entorno, capture_output=True)
    pid = subprocess.run(['pgrep', '-f', f'^{trun} daemon'], capture_output=True, text=True).stdout.split()
    for x in pid:
        if casa in subprocess.run(['ps', 'eww', x], capture_output=True, text=True).stdout:
            os.kill(int(x), 15)
    shutil.rmtree(base, ignore_errors=True)
    shutil.rmtree(casa, ignore_errors=True)
    ok = peor <= 5 and media < 80 and not any(codigos)
    print('CA-02:', 'pasa' if ok else 'NO pasa')
    return 0 if ok else 1


if __name__ == '__main__':
    sys.exit(main())
