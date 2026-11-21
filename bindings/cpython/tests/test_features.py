"""Tests of the composition of the feature classes."""
from __future__ import annotations

import unittest

import stuntgres
from stuntgres import _features

FAMILIES = (
    "_cur_copy", "_cur_copy_async", "_conn_servercur", "_conn_servercur_async",
    "_conn_tpc", "_conn_control",
)
CLASSES = (
    "BaseConnectionFeatures", "ConnectionFeatures", "AsyncConnectionFeatures",
    "BaseCursorFeatures", "CursorFeatures", "AsyncCursorFeatures",
)


class FeaturesTest(unittest.TestCase):
    def test_families(self) -> None:
        self.assertEqual(
            tuple(m.__name__.rsplit(".", 1)[1] for m in _features._FAMILIES), FAMILIES
        )
        for module in _features._FAMILIES:
            self.assertIsInstance(module.EXPORTS, tuple, module.__name__)

    def test_classes_keep_their_shape(self) -> None:
        for name in CLASSES:
            cls = getattr(_features, name)
            self.assertEqual(cls.__bases__, (object,), name)
            self.assertEqual(cls.__module__, "stuntgres._features", name)

    def test_exports_reach_the_package(self) -> None:
        expected = [n for m in _features._FAMILIES for n in m.EXPORTS]
        self.assertEqual(_features.__all__, expected)
        for name in expected:
            self.assertIs(getattr(stuntgres, name), getattr(_features, name), name)
            self.assertIn(name, stuntgres.__all__)

    def test_merge_copies_public_members_only(self) -> None:
        class Source:
            """Doc of the source."""

            flag = 7

            def hello(self) -> str:
                return "hello"

            @property
            def twice(self) -> int:
                return 2 * self.flag

        class Other:
            flag = 9

        class Target:
            """Doc of the target."""

        _features._merge(Target, Source, Other)
        target = Target()
        self.assertEqual(target.hello(), "hello")  # type: ignore[attr-defined]
        self.assertEqual(target.flag, 9)  # type: ignore[attr-defined]
        self.assertEqual(target.twice, 18)  # type: ignore[attr-defined]
        self.assertEqual(Target.__doc__, "Doc of the target.")
        self.assertEqual(Target.__bases__, (object,))

    def test_family_members_are_merged(self) -> None:
        pairs = (
            ("BaseConnectionFeatures", "_conn_tpc", "TpcBaseMixin"),
            ("ConnectionFeatures", "_conn_tpc", "TpcMixin"),
            ("ConnectionFeatures", "_conn_control", "ControlMixin"),
            ("ConnectionFeatures", "_conn_servercur", "ServerCursorMixin"),
            ("AsyncConnectionFeatures", "_conn_tpc", "AsyncTpcMixin"),
            ("AsyncConnectionFeatures", "_conn_control", "AsyncControlMixin"),
            ("AsyncConnectionFeatures", "_conn_servercur_async",
             "AsyncServerCursorMixin"),
            ("CursorFeatures", "_cur_copy", "CopyCursorMixin"),
            ("AsyncCursorFeatures", "_cur_copy_async", "AsyncCopyCursorMixin"),
        )
        modules = {m.__name__.rsplit(".", 1)[1]: m for m in _features._FAMILIES}
        for target_name, module_name, source_name in pairs:
            target = getattr(_features, target_name)
            source = getattr(modules[module_name], source_name)
            for name, value in vars(source).items():
                if not name.startswith("__"):
                    self.assertIs(vars(target)[name], value, (target_name, name))
