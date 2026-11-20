"""Stand-ins for the connection objects that adaptation reads."""
from __future__ import annotations

from typing import Any

from stuntgres.adapt import AdaptersMap, context_adapters


class FakePGconn:
    """What adaptation reads of a pq.PGconn: status, parameters, the encoding."""

    status = 0

    def __init__(
        self, parameters: dict[bytes, bytes] | None = None, encoding: str = "utf-8"
    ) -> None:
        self.parameters = dict(parameters or {})
        self._encoding = encoding

    def parameter_status(self, name: bytes) -> bytes | None:
        """Return a session parameter, None when unknown."""
        return self.parameters.get(name)


class FakeConnection:
    """An AdaptContext: `adapters`, `connection` (itself) and `pgconn`."""

    def __init__(self, pgconn: Any = None, adapters: AdaptersMap | None = None) -> None:
        self.pgconn = pgconn if pgconn is not None else FakePGconn()
        if adapters is None:
            adapters = AdaptersMap(context_adapters(None))
        self.adapters = adapters

    @property
    def connection(self) -> FakeConnection:
        """The connection is its own context."""
        return self
