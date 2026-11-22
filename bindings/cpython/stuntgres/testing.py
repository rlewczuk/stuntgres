"""Helpers for the tests of applications that use stuntgres."""
from __future__ import annotations

import uuid
from contextlib import contextmanager
from typing import Iterator

from . import errors as e
from ._conn_control import drop_cluster
from ._conn_core import logger
from .conninfo import make_conninfo

__all__ = ["temp_cluster"]


@contextmanager
def temp_cluster(dbname: str = "test", user: str = "test") -> Iterator[str]:
    """Yield the connection string of a new cluster; drop the cluster afterwards.

    The cluster has a name no other cluster has, so nothing else sees its
    data. Close every connection to it before the block ends: the drop fails
    with OperationalError while one is open.
    """
    host = "temp-" + uuid.uuid4().hex
    conninfo = make_conninfo(host=host, dbname=dbname, user=user)
    try:
        yield conninfo
    except BaseException:
        try:
            drop_cluster(host)
        except e.Error as exc:
            logger.warning("cluster %s was not dropped: %s", host, exc)
        raise
    else:
        drop_cluster(host)