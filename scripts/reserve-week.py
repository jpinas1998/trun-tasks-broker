#!/usr/bin/env python3
"""0009, CA-11: whether reserving what is used makes the jobs slower.

    python3 scripts/reserve-week.py [~/.trun/trun.db] [--days 7]

It compares, by project and runner, how long each second of CPU lasts on the days with `reserve = "used"` and on those with
"asked". More than 10 % higher is worth looking at. The setting is changed each day with
`trun config set admission.reserve asked` or `used`. It only reads the database.
"""

import argparse
import os
import sqlite3
import statistics
import time
from collections import defaultdict

LEAST = 5  # jobs of each kind, to compare them


def main():
    p = argparse.ArgumentParser()
    p.add_argument('db', nargs='?', default='~/.trun/trun.db')
    p.add_argument('--days', type=float, default=7)
    a = p.parse_args()
    db = sqlite3.connect(f'file:{os.path.expanduser(a.db)}?mode=ro', uri=True)
    # A day counts as one of "asked" if no job took less than what it was granted.
    rows = db.execute(
        """SELECT date(t_start/1000, 'unixepoch', 'localtime'), repo, COALESCE(NULLIF(kind, ''), runner), machine, cores_granted, cores_taken,
                  t_end - t_start - COALESCE(t_sync_ms, 0) - COALESCE(t_deps_ms, 0), cpu_ms - COALESCE(cpu_invalid_ms, 0)
           FROM jobs WHERE state IN ('ok', 'failed') AND cores_taken > 0 AND cores_granted >= cores_requested AND t_end >= ?""",
        [(time.time() - a.days * 86400) * 1000],
    ).fetchall()
    rows = [r for r in rows if r[6] > 0 and (r[7] or 0) >= 1000]  # with less than a second of CPU, the start weighs more
    used = {r[0] for r in rows if r[5] < r[4]}
    by = defaultdict(lambda: ([], []))
    for day, repo, runner, machine, _granted, _taken, lasts, cpu in rows:
        by[repo, runner, machine][day in used].append(lasts / cpu)
    print(f'{len(rows)} jobs measured. Days with "used": {", ".join(sorted(used)) or "none"}; with "asked": {", ".join(sorted({r[0] for r in rows} - used)) or "none"}\n')
    print(f'{"PROJECT":28}{"RUNNER":20}{"MACHINE":22}{"ASKED":>14}{"USED":>14}{"CHANGE":>9}')
    slower = 0
    for (repo, runner, machine), (asked, was) in sorted(by.items(), key=lambda x: -len(x[1][0]) - len(x[1][1])):
        if min(len(asked), len(was)) < LEAST:
            continue
        x, y = statistics.median(asked), statistics.median(was)
        slower += y > 1.1 * x
        print(f'{repo[:27]:28}{runner[:19]:20}{machine[:21]:22}{x:8.2f} ×{len(asked):<4}{y:8.2f} ×{len(was):<4}{100 * (y / x - 1):+7.0f} %')
    print(f'\n{slower} are more than 10 % slower. Seconds each second of CPU lasts, in the median, by how many jobs.')


if __name__ == '__main__':
    main()
