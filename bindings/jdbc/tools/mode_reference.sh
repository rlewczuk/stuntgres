# mode_reference.sh - reference mode: pgjdbc against the pinned PostgreSQL image.
. "$TOOLS/oracle_container.sh"

mode_start() {
    container_start
}

mode_stop() {
    owned_stop_all ORACLE || exit 3
}
