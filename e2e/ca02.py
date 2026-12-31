"""CA-02 and RNF-01: with 4 suites at once, the CPU does not go over 90 % for more than 5 s in a row and its average stays under 80 %.

    python3 e2e/ca02.py --trun dist/trun --pytest <venv>/bin/pytest --vitest <project with vitest> --minutes 30
    python3 e2e/ca02.py --trun dist/trun --pytest <venv>/bin/pytest --vitest <project with vitest> --scripts 4 --minutes 30
    python3 e2e/ca02.py --trun dist/trun --pytest <venv>/bin/pytest --waiting 16 --minutes 5
    python3 e2e/ca02.py --trun dist/trun --pytest <venv>/bin/pytest --long 3 --minutes 5

It launches two repos with `pytest -n auto` and two with `vitest run` in a loop, with trun's default
configuration and a TRUN_HOME of its own, and measures the total CPU every second: with iostat on macOS, and
from /proc/stat on Linux. The formal criterion is 30 minutes. With --waiting, they are that many `pytest` with
2 workers that wait more than half of the time: enough of them reach the most a machine grants, twice its
budget (0009, CA-10). If they do not, it is not met. With --long, they are that many copies of a suite of 100
s of CPU, which before measuring runs alone until it gets as many cores as a machine gives, 8 at the most
(0011, CA-13). With --scripts, next to the suites and in their folders there are that many scripts that trun does
not know, with 4 processes each (0016, CA-15). The other programs of the machine count too: close them.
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
BURN_SH = """for i in 1 2 3 4; do
  python3 -c 'import time; end = time.time() + 5
while time.time() < end: sum(k * k for k in range(2000))' &
done
wait
"""
BURN_TS = """import { it, expect } from 'vitest'
it('heavy', () => { const f = Date.now() + 3000; let x = 0; while (Date.now() < f) x += Math.sqrt(x + 1); expect(x).toBeGreaterThan(0) })
"""


def git(d, *args):
    subprocess.run(['git', '-c', 'user.name=ca02', '-c', 'user.email=ca02@example.com', *args], cwd=d, check=True, capture_output=True)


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
    p.add_argument('--long', type=int, default=0)
    p.add_argument('--scripts', type=int, default=0)
    p.add_argument('--minutes', type=float, default=30)
    a = p.parse_args()
    if not a.waiting and not a.long and not a.vitest:
        p.error('it needs --vitest, --waiting or --long')
    trun, seconds = os.path.abspath(a.trun), int(a.minutes * 60)
    base = Path(tempfile.mkdtemp(prefix='ca02'))
    home = tempfile.mkdtemp(prefix='trun', dir='/tmp')
    env = {k: v for k, v in os.environ.items() if not k.startswith('TRUN_')} | {'TRUN_HOME': home}
    suites, had = [], 0
    if a.long:  # the same project in several worktrees: what is learnt in one holds for the others
        first = base / 'py0'
        first.mkdir()
        (first / 'test_q.py').write_text(BURN_PY.replace('range(16)', 'range(100)').replace('+ 0.8', '+ 1').replace('WAIT', '0'))
        git(first, 'init', '-q')
        git(first, 'add', '.')
        git(first, 'commit', '-qm', 'test: a long suite')
        for i in range(1, a.long):
            git(first, 'worktree', 'add', '-q', '--detach', str(base / f'py{i}'))
        suites = [(base / f'py{i}', [trun, '--quiet', os.path.abspath(a.pytest), '-q', '-n', 'auto', '-p', 'no:cacheprovider']) for i in range(a.long)]
        for _ in range(4):  # 2, 4 and 8, and once more to see that it stays
            r = subprocess.run(suites[0][1], cwd=first, env=env, capture_output=True, text=True)
            if r.returncode:
                p.error(f'the suite does not pass:\n{r.stdout[-800:]}{r.stderr[-800:]}')
            before, had = had, json.loads(subprocess.run([trun, 'status', '--json'], env=env, capture_output=True, text=True).stdout)['recent'][0]['cores_granted']
            print(f'the suite alone: {had} cores')
            if had == before:
                break
    for i in range(0 if a.long else a.waiting or 2):
        d = base / f'py{i}'
        d.mkdir()
        (d / 'test_q.py').write_text(BURN_PY.replace('WAIT', '1.6' if a.waiting else '0'))
        suites.append((d, [trun, '--quiet', os.path.abspath(a.pytest), '-q', '-n', 'auto', '-p', 'no:cacheprovider']))
        if a.waiting:
            continue
        d = base / f'ts{i}'
        d.mkdir()
        (d / 'node_modules').symlink_to(Path(a.vitest).resolve() / 'node_modules')
        for k in range(6):
            (d / f'q{k}.test.ts').write_text(BURN_TS)
        suites.append((d, [trun, '--quiet', str(d / 'node_modules/.bin/vitest'), 'run']))
    for i in range(a.scripts):
        d = suites[i % len(suites)][0]
        (d / f'burn{i}.sh').write_text(BURN_SH)
        suites.append((d, [trun, '--quiet', 'sh', f'burn{i}.sh']))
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
    granted = budget = most = looks = beside = 0

    def look():
        nonlocal granted, budget, most, looks, beside
        while time.time() < end:
            try:
                s = json.loads(subprocess.run([trun, 'status', '--json'], env=env, capture_output=True, text=True).stdout)
            except ValueError:
                s = {}
            runners = [x.get('runner') == 'sh' for x in s.get('running') or []]
            looks, beside = looks + 1, beside + (True in runners and False in runners)
            each = [x.get('cores_granted', 0) for x in s.get('running') or []]
            granted, most = max(granted, sum(each)), max([most] + each)
            budget = max([budget] + [m['budget'] for m in s.get('machines') or []])
            time.sleep(2)

    if a.waiting or a.long or a.scripts:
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
    full = most >= had > 2 if a.long else not a.waiting or granted >= 2 * budget > 0
    if a.scripts:
        full = full and beside * 2 > looks
        print(f'a script next to a suite in {beside} of {looks} looks{"" if beside * 2 > looks else ": this does not measure the two at once, launch more"}')
    if a.long:
        print(f'one of them had {most} cores{"" if full else f": none got the {had} it can have, launch fewer" if had > 2 else ": alone it never got more than 2, so this measures nothing"}')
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
