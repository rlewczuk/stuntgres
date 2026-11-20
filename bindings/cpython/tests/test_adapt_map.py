"""Tests of the adaptation framework (stuntgres/adapt.py); no database."""
from __future__ import annotations

import threading
import unittest
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from tests.adapt_util import FakeConnection, FakePGconn


class UpperDumper(adapt.Dumper):
    """Dump str in upper case as text."""

    oid = 25

    def dump(self, obj: Any) -> bytes:
        """Return the upper-case text as bytes."""
        return str(obj).upper().encode()


class OtherDumper(adapt.Dumper):
    """A second dumper, to tell registrations apart."""

    def dump(self, obj: Any) -> bytes:
        """Return a recognizable constant instead of the input."""
        return b"other"


class BinaryDumper(OtherDumper):
    """A dumper that declares the binary format."""

    format = adapt.BINARY


class IntLoader(adapt.Loader):
    """Load decimal digits."""

    def load(self, data: bytes) -> int:
        """Parse decimal bytes as an integer."""
        return int(data)


class BinaryLoader(IntLoader):
    """A loader that declares the binary format."""

    format = adapt.BINARY


class Base:
    """A class with a subclass, for the MRO lookup."""


class Child(Base):
    """Subclass of Base."""


class ProtocolTest(unittest.TestCase):
    """Dumper and Loader base classes."""

    def test_constants(self) -> None:
        """Formats use the prescribed integer values."""
        self.assertEqual((adapt.TEXT, adapt.BINARY), (0, 1))

    def test_dumper(self) -> None:
        """Dumpers retain their context and declare the converted value's OID."""
        dumper = UpperDumper(str, None)
        self.assertIs(dumper.cls, str)
        self.assertIsNone(dumper.context)
        self.assertEqual(dumper.format, 0)
        self.assertEqual(dumper.dump("ab"), b"AB")
        self.assertEqual(dumper.dump_typed("ab"), (b"AB", 25))
        self.assertEqual(OtherDumper(str).dump_typed("x"), (b"other", 0))
        with self.assertRaises(NotImplementedError):
            adapt.Dumper(str).dump("x")

    def test_loader(self) -> None:
        """Loaders retain their OID and context and require an implementation."""
        context = adapt.AdaptersMap()
        loader = IntLoader(23, context)
        self.assertEqual(loader.oid, 23)
        self.assertIs(loader.context, context)
        self.assertEqual(loader.format, 0)
        self.assertEqual(loader.load(b"42"), 42)
        with self.assertRaises(NotImplementedError):
            adapt.Loader(23).load(b"1")


class AdaptersMapTest(unittest.TestCase):
    """Registration, lookup and inheritance of AdaptersMap."""

    def test_empty_map(self) -> None:
        """Missing registrations return defaults or the exact adaptation error."""
        m = adapt.AdaptersMap()
        self.assertIsNone(m.get_loader(23))
        self.assertEqual(m.get_array_oid(23), 0)
        with self.assertRaises(e.ProgrammingError) as caught:
            m.get_dumper(dict)
        self.assertEqual(
            str(caught.exception), "cannot adapt type 'dict' as a query parameter"
        )
        m.register_loader(0, IntLoader)
        self.assertIs(m.get_loader(0), IntLoader)
        self.assertIsNone(m.get_loader(23))

    def test_map_is_a_context(self) -> None:
        """A map supplies itself as adapters and has no connection."""
        m = adapt.AdaptersMap()
        self.assertIs(m.adapters, m)
        self.assertIsNone(m.connection)
        self.assertIs(adapt.context_adapters(m), m)

    def test_register_and_get(self) -> None:
        """Registrations are retrieved and later dumper registrations replace them."""
        m = adapt.AdaptersMap()
        m.register_dumper(str, UpperDumper)
        m.register_loader(23, IntLoader)
        m.register_array_oid(23, 1007)
        self.assertIs(m.get_dumper(str), UpperDumper)
        self.assertIs(m.get_dumper(str, adapt.TEXT), UpperDumper)
        self.assertIs(m.get_loader(23), IntLoader)
        self.assertEqual(m.get_array_oid(23), 1007)
        m.register_dumper(str, OtherDumper)
        self.assertIs(m.get_dumper(str), OtherDumper)

    def test_format_is_part_of_the_key(self) -> None:
        """Binary registrations do not satisfy text lookups."""
        m = adapt.AdaptersMap()
        m.register_dumper(str, BinaryDumper)
        m.register_loader(23, BinaryLoader)
        self.assertIs(m.get_dumper(str, adapt.BINARY), BinaryDumper)
        self.assertIs(m.get_loader(23, adapt.BINARY), BinaryLoader)
        self.assertIsNone(m.get_loader(23))
        with self.assertRaises(e.ProgrammingError):
            m.get_dumper(str)

    def test_lookup_follows_the_mro(self) -> None:
        """Dumper lookup selects the nearest registered class in the MRO."""
        m = adapt.AdaptersMap()
        m.register_dumper(Base, UpperDumper)
        self.assertIs(m.get_dumper(Child), UpperDumper)
        m.register_dumper(Child, OtherDumper)
        self.assertIs(m.get_dumper(Child), OtherDumper)
        self.assertIs(m.get_dumper(Base), UpperDumper)
        m.register_dumper(int, UpperDumper)
        m.register_dumper(bool, OtherDumper)
        self.assertIs(m.get_dumper(bool), OtherDumper)
        self.assertIs(m.get_dumper(int), UpperDumper)
        m.register_dumper(object, OtherDumper)
        self.assertIs(m.get_dumper(dict), OtherDumper)

    def test_argument_checks(self) -> None:
        """Invalid registration keys raise the prescribed TypeError messages."""
        m = adapt.AdaptersMap()
        with self.assertRaises(TypeError) as caught:
            m.register_dumper("str", UpperDumper)  # type: ignore[arg-type]
        self.assertEqual(str(caught.exception), "a class expected, got 'str'")
        with self.assertRaises(TypeError) as caught:
            m.register_loader("int4", IntLoader)  # type: ignore[arg-type]
        self.assertEqual(str(caught.exception), "an OID (int) expected, got 'int4'")

    def test_child_inherits_a_snapshot(self) -> None:
        """All registries share initially and isolate writes on either side."""
        parent = adapt.AdaptersMap()
        parent.register_dumper(str, UpperDumper)
        parent.register_loader(23, IntLoader)
        parent.register_array_oid(23, 1007)
        child = adapt.AdaptersMap(parent)
        self.assertIs(child.get_dumper(str), UpperDumper)
        self.assertIs(child.get_loader(23), IntLoader)
        self.assertEqual(child.get_array_oid(23), 1007)
        self.assertIs(child._dumpers, parent._dumpers)
        self.assertIs(child._loaders, parent._loaders)
        self.assertIs(child._array_oids, parent._array_oids)
        dumpers = parent._dumpers
        loaders = parent._loaders
        array_oids = parent._array_oids
        child.register_dumper(str, OtherDumper)
        child.register_loader(20, IntLoader)
        child.register_array_oid(20, 1016)
        self.assertIs(parent.get_dumper(str), UpperDumper)
        self.assertIsNone(parent.get_loader(20))
        self.assertEqual(parent.get_array_oid(20), 0)
        self.assertIsNot(child._dumpers, dumpers)
        self.assertIsNot(child._loaders, loaders)
        self.assertIsNot(child._array_oids, array_oids)
        self.assertEqual(dumpers, {(str, 0): UpperDumper})
        self.assertEqual(loaders, {(23, 0): IntLoader})
        self.assertEqual(array_oids, {23: 1007})
        parent.register_loader(21, IntLoader)
        self.assertIsNone(child.get_loader(21))
        parent.register_dumper(str, BinaryDumper)
        parent.register_array_oid(23, 9999)
        with self.assertRaises(e.ProgrammingError):
            child.get_dumper(str, adapt.BINARY)
        self.assertIs(child.get_dumper(str), OtherDumper)
        self.assertIs(child.get_loader(23), IntLoader)
        self.assertEqual(child.get_array_oid(23), 1007)
        self.assertIsNot(parent._dumpers, dumpers)
        self.assertIsNot(parent._loaders, loaders)
        self.assertIsNot(parent._array_oids, array_oids)
        self.assertEqual(dumpers, {(str, 0): UpperDumper})
        self.assertEqual(loaders, {(23, 0): IntLoader})
        self.assertEqual(array_oids, {23: 1007})
        grandchild = adapt.AdaptersMap(child)
        self.assertIs(grandchild.get_dumper(str), OtherDumper)
        self.assertIs(grandchild._dumpers, child._dumpers)
        self.assertIs(grandchild._loaders, child._loaders)
        self.assertIs(grandchild._array_oids, child._array_oids)

    def test_registration_from_threads(self) -> None:
        """Concurrent writers retain all disjoint loader registrations."""
        m = adapt.AdaptersMap()

        def work(start: int) -> None:
            """Register one writer's disjoint OID range."""
            for oid in range(start, start + 200):
                m.register_loader(oid, IntLoader)

        threads = [threading.Thread(target=work, args=(n * 200,)) for n in range(8)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join()
        self.assertEqual(len(m._loaders), 1600)


class ContextTest(unittest.TestCase):
    """The context helper functions."""

    def test_no_context(self) -> None:
        """An absent context uses safe session defaults and the global map."""
        self.assertIsNone(adapt.context_pgconn(None))
        self.assertEqual(adapt.context_encoding(None), "utf-8")
        self.assertIsNone(adapt.context_parameter(None, b"TimeZone"))
        from stuntgres import _defaults

        self.assertIs(adapt.context_adapters(None), _defaults.adapters)
        self.assertIsInstance(_defaults.adapters, adapt.AdaptersMap)

    def test_map_context_has_no_connection(self) -> None:
        """A map context has no connection and uses the default encoding."""
        m = adapt.AdaptersMap()
        self.assertIsNone(adapt.context_pgconn(m))
        self.assertEqual(adapt.context_encoding(m), "utf-8")

    def test_connection_context(self) -> None:
        """A healthy connection supplies its identity, encoding and parameters."""
        pgconn = FakePGconn({b"TimeZone": b"Europe/Warsaw"}, "iso8859-2")
        conn = FakeConnection(pgconn, adapt.AdaptersMap())
        self.assertIs(adapt.context_pgconn(conn), pgconn)
        self.assertIs(adapt.context_adapters(conn), conn.adapters)
        self.assertEqual(adapt.context_encoding(conn), "iso8859-2")
        self.assertEqual(adapt.context_parameter(conn, b"TimeZone"), b"Europe/Warsaw")
        self.assertIsNone(adapt.context_parameter(conn, b"DateStyle"))
        parameters = {b"TimeZone": b"UTC"}
        owned = FakePGconn(parameters)
        parameters[b"TimeZone"] = b"Europe/Warsaw"
        parameters[b"DateStyle"] = b"ISO, MDY"
        self.assertEqual(owned.parameter_status(b"TimeZone"), b"UTC")
        self.assertIsNone(owned.parameter_status(b"DateStyle"))

    def test_broken_connection_counts_as_none(self) -> None:
        """Broken or missing PGconn objects suppress session facts."""
        pgconn = FakePGconn({b"TimeZone": b"UTC"}, "iso8859-2")
        pgconn.status = 1
        conn = FakeConnection(pgconn, adapt.AdaptersMap())
        self.assertIsNone(adapt.context_pgconn(conn))
        self.assertEqual(adapt.context_encoding(conn), "utf-8")
        self.assertIsNone(adapt.context_parameter(conn, b"TimeZone"))
        conn.pgconn = None
        self.assertIsNone(adapt.context_pgconn(conn))
        self.assertEqual(adapt.context_encoding(conn), "utf-8")
        self.assertIsNone(adapt.context_parameter(conn, b"TimeZone"))

    def test_fake_connection_defaults(self) -> None:
        """A default fake connection is healthy and snapshots global adapters."""
        conn = FakeConnection()
        self.assertIs(conn.connection, conn)
        self.assertEqual(conn.pgconn.status, 0)
        self.assertIsInstance(conn.adapters, adapt.AdaptersMap)
        self.assertIsNot(conn.adapters, adapt.context_adapters(None))
