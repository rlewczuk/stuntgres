from __future__ import annotations

from typing import Any, Callable, TYPE_CHECKING

if TYPE_CHECKING:
    from .pq import PGconn, PGresult


class Warning(Exception):  # noqa: A001
    """Report a database warning."""

    __module__ = "stuntgres"


class Error(Exception):
    """Represent a binding error with optional native context."""

    __module__ = "stuntgres"
    sqlstate: str | None = None

    def __init__(
        self,
        *args: Any,
        pgconn: PGconn | None = None,
        pgresult: PGresult | None = None,
    ) -> None:
        """Preserve exception arguments and native context objects."""
        super().__init__(*args)
        self.pgconn = pgconn
        self.pgresult = pgresult

    @property
    def diag(self) -> Any:
        """Return diagnostics supplied by the currently installed factory."""
        factory = _diag_factory
        return None if factory is None else factory(self)


class InterfaceError(Error):
    """Report incorrect use of the binding interface."""

    __module__ = "stuntgres"


class DatabaseError(Error):
    """Represent an error related to database operation."""

    __module__ = "stuntgres"


class DataError(DatabaseError):
    """Report invalid or out-of-range data."""

    __module__ = "stuntgres"


class OperationalError(DatabaseError):
    """Report a failure while operating a database connection."""

    __module__ = "stuntgres"


class IntegrityError(DatabaseError):
    """Report a violation of database integrity."""

    __module__ = "stuntgres"


class InternalError(DatabaseError):
    """Report an unexpected internal database condition."""

    __module__ = "stuntgres"


class ProgrammingError(DatabaseError):
    """Report an error in a database command or its use."""

    __module__ = "stuntgres"


class NotSupportedError(DatabaseError):
    """Report an operation that is not supported."""

    __module__ = "stuntgres"


class ConnectionTimeout(OperationalError):
    """Report expiration of a connection deadline."""

    __module__ = "stuntgres"


class CancellationTimeout(OperationalError):
    """Report expiration of a cancellation deadline."""

    __module__ = "stuntgres"


class WaitTimeout(OperationalError):
    """Report expiration of a readiness wait deadline."""

    __module__ = "stuntgres"


_diag_factory: Callable[[Error], Any] | None = None
