#!/usr/bin/env python3
"""Run the tests of bindings/cpython against an installed copy of the package.

    python3 bindings/cpython/tools/runinstalled.py SITE --mode <mode> [selector ...]

SITE is a directory that holds the unpacked wheel. The package stuntgres is
imported from SITE; the tests and the runner are those of the source tree.
"""
from __future__ import annotations

import os
import sys
from typing import Sequence

EXIT_USAGE, EXIT_NO_START = 2, 3


def main(argv: Sequence[str] | None = None) -> int:
    args = list(sys.argv[1:] if argv is None else argv)
    if not args or args[0].startswith("-"):
        print(
            "usage: runinstalled.py SITE --mode <mode> [selector ...]", file=sys.stderr
        )
        return EXIT_USAGE
    site = os.path.abspath(args[0])
    wanted = os.path.join(site, "stuntgres")
    if not os.path.isfile(os.path.join(wanted, "__init__.py")):
        print(f"runinstalled: no package stuntgres in {site}", file=sys.stderr)
        return EXIT_NO_START
    sys.path.insert(0, site)
    import stuntgres

    found = os.path.dirname(os.path.abspath(stuntgres.__file__))
    if found != wanted:
        print(
            f"runinstalled: stuntgres was imported from {found}, not from {wanted}",
            file=sys.stderr,
        )
        return EXIT_NO_START
    # The runner puts the source tree first on sys.path; the package is already
    # imported, so the tests get the installed one.
    import runtests

    return runtests.main(args[1:])


if __name__ == "__main__":
    sys.exit(main())
