"""CA-02 and RNF-01: with 4 suites at once, the CPU does not go over 90 % for more than 5 s in a row and its average stays under 80 %.

    python3 e2e/ca02.py --trun dist/trun --pytest <venv>/bin/pytest --vitest <project with vitest> --minutes 30
    python3 e2e/ca02.py --trun dist/trun --pytest <venv>/bin/pytest --waiting 12 --minutes 5

It launches two repos with `pytest -n auto` and two with `vitest run` in a loop, with trun's default configuration and a
TRUN_HOME of its own, and measures the total CPU every second: with iostat on macOS, and from /proc/stat on Linux. The formal
criterion is 30 minutes. With --waiting, they are that many `pytest` with 2 workers that wait a bit more than half of the
time: enough of them reach the most a machine grants, twice its budget (0009, CA-10). If they do not, it is not met. The other programs of the machine count too: close them.
"""

import argparse
import json
import os
import shutil
import statistics
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

BURN_PY = """import pytest, time
@pytest.mark.parametrize('i', range(16))
def test_heavy(i):
    end = time.time() + 0.8
    while time.time() < end:
        sum(k * k for k in range(2000))
    time.sleep(WAIT)
"""
BURN_TS = """import { it, expect } from 'vitest'
it('heavy', () => { const f = Date.now() + 3000; let x = 0; while (Date.now() < f) x += Math.sqrt(x + 1); expect(x).toBeGreaterThan(0) })
"""


def ticks():
    """What the CPUs of a Linux have spent since it started: all of it, and doing nothing."""
    f = [int(x) for x in Path('/proc/stat').read_text().split('\n', 1)[0].split()[1:9]]
    return sum(f), f[3] + f[4]


def measure(seconds):
    """The total CPU of each second, in %."""
    if sys.platform == 'darwin':
        lines = subprocess.run(['iostat', '-n', '0', '-w', '1', '-c', str(seconds + 1)], capture_output=True, text=True).stdout.splitlines()
        # The first figure of iostat is the average since the machine started.
        return [100 - int(x.split()[2]) for x in lines if x.split() and x.split()[0].isdigit()][1:]
    cpu, before = [], ticks()
    for _ in range(seconds):
        time.sleep(1)
        now = ticks()
        cpu.append(round(100 * (1 - (now[1] - before[1]) / max(1, now[0] - before[0]))))
        before = now
    return cpu


def main():
    p = argparse.ArgumentParser()
    p.add_argument('--trun', required=True)
    p.add_argument('--pytest', required=True)
    p.add_argument('--vitest')
    p.add_argument('--waiting', type=int, default=0)
    p.add_argument('--minutes', type=float, default=30)
    a = p.parse_args()
    if not a.waiting and not a.vitest:
        p.error('it needs --vitest, or --waiting')
    trun, seconds = os.path.abspath(a.trun), int(a.minutes * 60)
    base = Path(tempfile.mkdtemp(prefix='ca02'))
    home = tempfile.mkdtemp(prefix='trun', dir='/tmp')
    env = {k: v for k, v in os.environ.items() if not k.startswith('TRUN_')} | {'TRUN_HOME': home}
    suites = []
    for i in range(a.waiting or 2):
        d = base / f'py{i}'
        d.mkdir()
        (d / 'test_q.py').write_text(BURN_PY.replace('WAIT', '1.0' if a.waiting else '0'))
        suites.append((d, [trun, '--quiet', os.path.abspath(a.pytest), '-q', '-n', 'auto', '-p', 'no:cacheprovider']))
        if a.waiting:
            continue
        d = base / f'ts{i}'
        d.mkdir()
        (d / 'node_modules').symlink_to(Path(a.vitest).resolve() / 'node_modules')
        for k in range(6):
            (d / f'q{k}.test.ts').write_text(BURN_TS)
        suites.append((d, [trun, '--quiet', str(d / 'node_modules/.bin/vitest'), 'run']))
    end, codes, lock = time.time() + seconds, [], threading.Lock()

    def loop(d, command):
        while time.time() < end:
            r = subprocess.run(command, cwd=d, env=env, capture_output=True, text=True)
            with lock:
                codes.append(r.returncode)
                if r.returncode:
                    print(r.stdout[-800:], r.stderr[-800:], file=sys.stderr)

    threads = [threading.Thread(target=loop, args=s) for s in suites]
    for t in threads:
        t.start()
    granted = budget = 0

    def look():
        nonlocal granted, budget
        while time.time() < end:
            try:
                s = json.loads(subprocess.run([trun, 'status', '--json'], env=env, capture_output=True, text=True).stdout)
            except ValueError:
                s = {}
            granted = max(granted, sum(x.get('cores_granted', 0) for x in s.get('running') or []))
            budget = max([budget] + [m['budget'] for m in s.get('machines') or []])
            time.sleep(2)

    if a.waiting:
        threads.append(threading.Thread(target=look))
        threads[-1].start()
    cpu = measure(seconds)
    for t in threads:
        t.join()
    streak = worst = 0
    for c in cpu:
        streak = streak + 1 if c > 90 else 0
        worst = max(worst, streak)
    mean = statistics.mean(cpu)
    print(subprocess.run([trun, 'stats'], env=env, capture_output=True, text=True).stdout)
    print(f'{len(cpu)} s measured · average CPU {mean:.0f} % · maximum {max(cpu)} % · longest streak over 90 %: {worst} s')
    print(f'{len(codes)} jobs, {sum(1 for c in codes if c)} with an exit other than 0')
    full = not a.waiting or granted >= 2 * budget > 0
    if a.waiting:
        print(f'{granted} cores granted at once, of a budget of {budget}{"" if full else ": the ceiling was not reached, launch more"}')
    subprocess.run([trun, 'pause'], env=env, capture_output=True)
    pids = subprocess.run(['pgrep', '-f', f'^{trun} daemon'], capture_output=True, text=True).stdout.split()
    for x in pids:
        if home in subprocess.run(['ps', 'eww', x], capture_output=True, text=True).stdout:
            os.kill(int(x), 15)
    shutil.rmtree(base, ignore_errors=True)
    shutil.rmtree(home, ignore_errors=True)
    ok = worst <= 5 and mean < 80 and not any(codes) and full
    print('RNF-01:', 'passes' if ok else 'does NOT pass')
    return 0 if ok else 1


if __name__ == '__main__':
    sys.exit(main())
