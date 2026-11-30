from pathlib import Path

import pytest
import stuntgres
from stuntgres.testing import temp_cluster

from shop.store import Store

SCHEMA = Path(__file__).resolve().parent.parent / "schema.sql"


@pytest.fixture
def conninfo():
    # A new, empty in-process database with a unique name. It is dropped at the end of
    # the test; that fails while a connection is still open, so leaks are noticed.
    with temp_cluster() as conninfo:
        yield conninfo


@pytest.fixture
def conn(conninfo):
    with stuntgres.connect(conninfo, autocommit=True) as conn:
        # Without parameters, execute() accepts a script of several statements.
        conn.execute(SCHEMA.read_text())
        yield conn


@pytest.fixture
def store(conn):
    return Store(conn)
