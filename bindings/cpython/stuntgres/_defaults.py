"""The global adapters map with the adapters of the core types."""
from __future__ import annotations

from .adapt import AdaptersMap
from .types import array, datetime, interval, json, numeric, string, timestamp
from .types import list as list_
from .types import uuid

adapters = AdaptersMap()

for _module in (
    numeric, string, datetime, timestamp, interval, uuid, json, array, list_
):
    _module.register_default_adapters(adapters)
del _module
