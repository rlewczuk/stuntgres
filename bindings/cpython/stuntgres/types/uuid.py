"""Adapters of uuid."""
from __future__ import annotations

import uuid
from typing import Any

from .. import _oids
from ..adapt import AdaptersMap, Dumper, Loader


class UUIDDumper(Dumper):
    """uuid.UUID -> uuid."""

    oid = _oids.UUID_OID

    def dump(self, obj: Any) -> bytes:
        """Return the 36-character form with hyphens."""
        return str(obj).encode("ascii")


class UUIDLoader(Loader):
    """uuid -> uuid.UUID."""

    def load(self, data: bytes) -> uuid.UUID:
        """Return the UUID."""
        return uuid.UUID(data.decode("ascii"))


def register_default_adapters(adapters: AdaptersMap) -> None:
    """Register the adapters of this module in a map."""
    adapters.register_dumper(uuid.UUID, UUIDDumper)
    adapters.register_loader(_oids.UUID_OID, UUIDLoader)
