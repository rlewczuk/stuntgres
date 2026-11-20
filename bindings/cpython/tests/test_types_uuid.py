"""Tests of stuntgres/types/uuid.py; no database."""
from __future__ import annotations

import unittest
import uuid

from stuntgres import adapt
from stuntgres._transformer import Transformer
from stuntgres.types import uuid as module

U = uuid.UUID("a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11")


def make() -> Transformer:
    """A transformer whose map holds only the adapters of the module."""
    m = adapt.AdaptersMap()
    module.register_default_adapters(m)
    return Transformer(m)


class UUIDTest(unittest.TestCase):
    """uuid.UUID in both directions."""

    def test_dump(self) -> None:
        eq = self.assertEqual
        eq(
            make().dump_sequence([U]),
            ([b"a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"], [2950]),
        )
        eq(
            make().dump_sequence([uuid.UUID(int=0)]),
            ([b"00000000-0000-0000-0000-000000000000"], [2950]),
        )

    def test_load(self) -> None:
        eq = self.assertEqual
        loader = make().get_loader(2950)
        eq(loader.load(b"a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"), U)
        eq(loader.load(b"00000000-0000-0000-0000-000000000000"), uuid.UUID(int=0))
        eq(
            loader.load(b"ffffffff-ffff-ffff-ffff-ffffffffffff"),
            uuid.UUID(int=2**128 - 1),
        )
        self.assertIs(
            type(loader.load(b"a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11")),
            uuid.UUID,
        )

    def test_registration(self) -> None:
        m = adapt.AdaptersMap()
        module.register_default_adapters(m)
        self.assertIs(m.get_dumper(uuid.UUID), module.UUIDDumper)
        self.assertIs(m.get_loader(2950), module.UUIDLoader)
