"""Facts about a connection: where it leads and what the session reports."""
from __future__ import annotations

from typing import TYPE_CHECKING

from .conninfo import _quote
from .pq import ConnStatus, TransactionStatus

if TYPE_CHECKING:
    from .pq import PGconn


class ConnectionInfo:
    """Read-only facts of a connection (Connection.info)."""

    __module__ = "stuntgres"

    def __init__(self, pgconn: PGconn) -> None:
        self.pgconn = pgconn

    @property
    def encoding(self) -> str:
        """The Python codec of the session's client encoding."""
        return self.pgconn._encoding

    def _decode(self, value: bytes) -> str:
        return value.decode(self.encoding, "replace")

    @property
    def host(self) -> str:
        """The host (with stuntgres: the cluster name) of the connection."""
        return self._decode(self.pgconn.host)

    @property
    def port(self) -> int:
        """The port of the connection."""
        return int(self._decode(self.pgconn.port))

    @property
    def dbname(self) -> str:
        """The database of the connection."""
        return self._decode(self.pgconn.db)

    @property
    def user(self) -> str:
        """The role of the connection."""
        return self._decode(self.pgconn.user)

    @property
    def password(self) -> str:
        """The password given for the connection."""
        return self._decode(self.pgconn.password)

    @property
    def options(self) -> str:
        """The command-line options given in the connection string."""
        return self._decode(self.pgconn.options)

    def get_parameters(self) -> dict[str, str]:
        """Return the connection options that differ from the built-in default.

        The password is never included.
        """
        return {
            self._decode(option.keyword): self._decode(option.val)
            for option in self.pgconn.info
            if option.val is not None
            and option.keyword != b"password"
            and option.val != option.compiled
        }

    @property
    def dsn(self) -> str:
        """A connection string for get_parameters(): no password in it."""
        return " ".join(
            f"{keyword}={_quote(value)}"
            for keyword, value in self.get_parameters().items()
        )

    @property
    def status(self) -> ConnStatus:
        """The status of the connection."""
        return ConnStatus(self.pgconn.status)

    @property
    def transaction_status(self) -> TransactionStatus:
        """The transaction status of the session."""
        return TransactionStatus(self.pgconn.transaction_status)

    def parameter_status(self, name: str) -> str | None:
        """Return a parameter the server reports, None when it reports none."""
        value = self.pgconn.parameter_status(name.encode(self.encoding))
        return None if value is None else self._decode(value)

    @property
    def server_version(self) -> int:
        """The server version as a number, for example 180006."""
        return self.pgconn.server_version

    @property
    def backend_pid(self) -> int:
        """The process ID of the session on the server."""
        return self.pgconn.backend_pid

    @property
    def error_message(self) -> str:
        """The last error message of the connection, without trailing newline."""
        return self._decode(self.pgconn.error_message).rstrip("\n")
