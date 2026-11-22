#!/usr/bin/env python3
"""Smoke test of an installed stuntgres wheel.

    python3 -I bindings/cpython/tools/wheel_smoke.py SITE [--conninfo STRING]

SITE is the directory the wheel was unpacked into. Run it with -I, so that
nothing but SITE and the standard library is importable. Prints one line and
exits 0 when every check passes; a failed check raises.
"""
from __future__ import annotations

import argparse
import os
import sys
import threading
import warnings
from typing import Any, Sequence

FORK_MESSAGE = "libspq cannot be used in a process forked after the library was loaded"


def mapped() -> list[str]:
    """Paths of the libspq and libpq libraries mapped into this process."""
    paths = set()
    with open("/proc/self/maps", encoding="ascii", errors="replace") as fh:
        for line in fh:
            fields = line.split(None, 5)
            if len(fields) == 6:
                paths.add(fields[5].strip())
    return sorted(p for p in paths if "libspq" in p or "libpq" in p)


def check(condition: Any, what: str) -> None:
    if not condition:
        raise AssertionError(what)


def one_query(stuntgres: Any, conninfo: str, number: int, out: list[Any]) -> None:
    conn = stuntgres.connect(conninfo)
    try:
        out.append(conn.execute("select %s::int4 * 2", (number,)).fetchone())
    finally:
        conn.close()


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="wheel_smoke.py")
    parser.add_argument("site")
    parser.add_argument("--conninfo", default=None)
    args = parser.parse_args(argv)
    site = os.path.abspath(args.site)
    seam = bool(os.environ.get("_STUNTGRES_TEST_LIBPQ"))
    conninfo = args.conninfo or f"host=smoke-{os.getpid()} dbname=smoke user=smoke"
    sys.path.insert(0, site)

    # 1. Importing the package maps no native library.
    import stuntgres

    package = os.path.join(site, "stuntgres")
    check(
        os.path.dirname(os.path.abspath(stuntgres.__file__)) == package,
        f"stuntgres was imported from {stuntgres.__file__}, not from {package}",
    )
    check(mapped() == [], f"import stuntgres mapped {mapped()}")

    # 2. Connect, query, commit, close; the library is the one the wheel carries.
    conn = stuntgres.connect(conninfo)
    bundled = os.path.join(package, "_lib", "libspq.so")
    if not seam:
        from stuntgres.pq import _loader

        loaded = _loader.load()
        check(loaded.flavor == "libspq", f"loaded a {loaded.flavor}")
        check(loaded.path == bundled, f"loaded {loaded.path}, not {bundled}")
        check(mapped() == [os.path.realpath(bundled)], f"mapped: {mapped()}")
    cur = conn.cursor()
    cur.execute("create table smoke (id int4 primary key, name text)")
    cur.execute("insert into smoke values (%s, %s), (%s, %s)", (1, "pen", 2, None))
    cur.execute("select id, name from smoke order by id")
    check(cur.fetchall() == [(1, "pen"), (2, None)], "wrong rows")
    conn.commit()

    # 3. A forked child cannot connect; the parent goes on.
    with warnings.catch_warnings():
        warnings.simplefilter("ignore", DeprecationWarning)
        pid = os.fork()
    if pid == 0:
        code = 1
        try:
            stuntgres.connect(conninfo)
        except stuntgres.InterfaceError as exc:
            code = 0 if str(exc) == FORK_MESSAGE else 2
        except BaseException:
            code = 3
        finally:
            os._exit(code)
    _, status = os.waitpid(pid, 0)
    check(os.waitstatus_to_exitcode(status) == 0, f"forked child: status {status}")
    check(conn.execute("select count(*) from smoke").fetchone() == (2,), "parent")
    conn.rollback()

    # 4. Two threads use two connections.
    results: list[Any] = []
    threads = [
        threading.Thread(target=one_query, args=(stuntgres, conninfo, n, results))
        for n in (10, 20)
    ]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join(60)
    check(sorted(results) == [(20,), (40,)], f"threads: {results}")

    conn.execute("drop table smoke")
    conn.commit()
    conn.close()
    if not seam:
        stuntgres.drop_cluster(f"smoke-{os.getpid()}")
    print(f"wheel smoke test passed: stuntgres {stuntgres.__version__}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
