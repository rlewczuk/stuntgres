"""executemany: one statement, many parameter sets."""
from __future__ import annotations

from typing import TYPE_CHECKING, Iterable

from . import generators
from ._cur_core import CurCore
from ._cur_results import check_results
from ._gentypes import PQGen
from ._queries import Params, Query
from ._transformer import Transformer

if TYPE_CHECKING:
    from .pq import PGresult


class ManyMixin(CurCore):
    """Runs the statement once per parameter set, one round trip each."""

    def _executemany_gen(
        self, query: Query, params_seq: Iterable[Params], returning: bool = False
    ) -> PQGen[None]:
        self._check_usable()
        self._reset()
        tx = Transformer(self)  # type: ignore[arg-type]
        pgconn = self._conn.pgconn
        kept: list[PGresult] = []
        total = 0
        try:
            for params in params_seq:
                sql, dumped, oids = self._convert(tx, query, params)
                yield from self._conn._start_query()
                self._send(sql, dumped, oids)
                results = yield from generators.execute(pgconn)
                yield from check_results(pgconn, results)
                if returning:
                    kept.extend(results)
                    continue
                for result in results:
                    total += result.command_tuples or 0
                    result.clear()
        except BaseException:
            for result in kept:
                result.clear()
            raise
        if kept:
            self._set_results(kept, tx)
        else:
            self._rowcount = total
