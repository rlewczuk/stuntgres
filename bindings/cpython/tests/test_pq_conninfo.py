"""Literal connection-option metadata and parsing contracts."""
from __future__ import annotations

from stuntgres import errors
from stuntgres.pq import Conninfo, ConninfoOption
from tests import support


class ConninfoTest(support.LibraryTestCase):
    """Exercise public Conninfo operations against the selected library."""

    def test_defaults(self) -> None:
        """Expose typed defaults including the prescribed connection keywords."""
        opts = Conninfo.get_defaults()
        self.assertGreaterEqual(len(opts), 40)
        for option in opts:
            self.assertIsInstance(option, ConninfoOption)
        keywords = {option.keyword for option in opts}
        for keyword in (
            b"host",
            b"port",
            b"dbname",
            b"user",
            b"password",
            b"options",
            b"application_name",
            b"client_encoding",
            b"sslmode",
            b"connect_timeout",
        ):
            with self.subTest(keyword=keyword):
                self.assertIn(keyword, keywords)

    @support.only_modes("oracle", "server")
    def test_default_port_option(self) -> None:
        """Return the complete literal PostgreSQL default-port record."""
        options = {option.keyword: option for option in Conninfo.get_defaults()}
        self.assertEqual(
            options[b"port"],
            ConninfoOption(
                keyword=b"port",
                envvar=b"PGPORT",
                compiled=b"5432",
                val=b"5432",
                label=b"Database-Port",
                dispchar=b"",
                dispsize=6,
            ),
        )

    def test_parse(self) -> None:
        """Preserve quoted keyword values and leave unspecified values unset."""
        options = {
            option.keyword: option.val
            for option in Conninfo.parse(b"host=h1 port=5433 dbname='my db' user=u")
        }
        self.assertEqual(options[b"host"], b"h1")
        self.assertEqual(options[b"port"], b"5433")
        self.assertEqual(options[b"dbname"], b"my db")
        self.assertEqual(options[b"user"], b"u")
        self.assertIsNone(options[b"password"])

    def test_parse_uri(self) -> None:
        """Parse URI credentials, address, database and query options."""
        options = {
            option.keyword: option.val
            for option in Conninfo.parse(
                b"postgresql://u:pw@h2:7/d2?application_name=app"
            )
        }
        self.assertEqual(options[b"host"], b"h2")
        self.assertEqual(options[b"port"], b"7")
        self.assertEqual(options[b"dbname"], b"d2")
        self.assertEqual(options[b"user"], b"u")
        self.assertEqual(options[b"password"], b"pw")
        self.assertEqual(options[b"application_name"], b"app")

    def test_parse_empty(self) -> None:
        """Leave every option unset when parsing an empty connection string."""
        self.assertTrue(all(option.val is None for option in Conninfo.parse(b"")))

    def test_parse_errors(self) -> None:
        """Report the exact PostgreSQL diagnostics for malformed conninfo."""
        for conninfo, message in (
            (b"nonsense", 'missing "=" after "nonsense" in connection info string'),
            (b"nosuchkw=1", 'invalid connection option "nosuchkw"'),
            (b"host='abc", "unterminated quoted string in connection info string"),
        ):
            with self.subTest(conninfo=conninfo):
                with self.assertRaises(errors.OperationalError) as caught:
                    Conninfo.parse(conninfo)
                self.assertEqual(str(caught.exception), message)

    def test_parse_type(self) -> None:
        """Reject a text argument with the exact bytes-required diagnostic."""
        with self.assertRaises(TypeError) as caught:
            Conninfo.parse("host=x")
        self.assertEqual(str(caught.exception), "bytes expected, got str")
