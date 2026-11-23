# mode_oracle.sh - oracle mode: this driver through libpq 18 against the pinned
# PostgreSQL image.
. "$TOOLS/oracle_container.sh"
. "$TOOLS/libpq18.sh"

mode_start() {
    libpq18_ensure
    container_start
}

mode_stop() {
    owned_stop_all ORACLE LIBPQ18 || exit 3
}
