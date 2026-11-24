# mode_server.sh - invocation-owned server mode, sourced by run_mode.sh.
. "$TOOLS/libpq18.sh"

SERVER_POOL=64
SERVER_WORKDIR=
SERVER_ID=
SERVER_FD=
SERVER_ARMED=0
SERVER_VERIFIER='$pbkdf2-sha256$i=4096$c3R1bnRncmVzLWpkYmMtMA$'
SERVER_VERIFIER+='UpbRp90l4rST2l0vzUE9y9lS6F5yUM1/kPUl1yF19zQ'

server_identity() {
    [ -n "$SERVER_WORKDIR" ] && [ ! -L "$SERVER_WORKDIR" ] &&
        [ -d "$SERVER_WORKDIR" ] &&
        [ "$(stat -Lc '%d:%i' -- "$SERVER_WORKDIR")" = "$SERVER_ID" ] &&
        [ "$(stat -Lc '%d:%i' -- "/proc/$$/fd/$SERVER_FD")" = "$SERVER_ID" ]
}

# Called with INT/TERM deferred until the slot and descriptor are published.
server_prepare() {
    local names=t000 i
    SERVER_WORKDIR=$(umask 077; mktemp -d "$TARGET_DIR/server-XXXXXXXXXXXXXXXXXXXXXXXX") ||
        return 1
    SERVER_ID=$(stat -Lc '%d:%i' -- "$SERVER_WORKDIR") || return 1
    exec {SERVER_FD}<"$SERVER_WORKDIR" || return 1
    server_identity || return 1
    for ((i = 1; i < SERVER_POOL; i++)); do
        names=$names,$(printf 't%03d' "$i")
    done
    (umask 077; printf 'stuntgres:%s:%s\n' "$SERVER_VERIFIER" "$names" \
        >"$SERVER_WORKDIR/users") || return 1
    chmod 600 "$SERVER_WORKDIR/users" || return 1
}

# No PID parsing or raw signalling: this is only the CLI's authenticated fallback.
server_fallback() {
    local intent number failed=0
    for intent in "$SERVER_WORKDIR"/generation-*.intent; do
        [ -e "$intent" ] || continue
        number=${intent##*/generation-}
        number=${number%.intent}
        case $number in ''|*[!0-9]*) failed=1; continue ;; esac
        [ ! -L "$intent" ] && [ -f "$intent" ] || { failed=1; continue; }
        [ ! -e "$SERVER_WORKDIR/generation-$number.complete" ] || continue
        "$TARGET_DIR/stuntgres" stop -p "$SERVER_WORKDIR/stuntgres-$number.pidfile" \
            >>"$SERVER_WORKDIR/fallback.log" 2>&1 || failed=1
        # Stop success is not Java wait completion or terminal launch authority.
        failed=1
    done
    [ "$failed" = 0 ]
}

# The terminal receipt promises no future launch; each intent needs its own receipt.
server_resolved() {
    local intent number count=0 terminal
    [ ! -e "$SERVER_WORKDIR/backend.retiring" ] &&
        [ ! -L "$SERVER_WORKDIR/backend.retiring" ] || return 1
    [ ! -L "$SERVER_WORKDIR/backend.closed" ] &&
        [ -f "$SERVER_WORKDIR/backend.closed" ] || return 1
    IFS= read -r terminal <"$SERVER_WORKDIR/backend.closed" || return 1
    [[ $terminal =~ ^(0|[1-9][0-9]*)$ ]] || return 1
    for intent in "$SERVER_WORKDIR"/generation-*.intent; do
        [ -e "$intent" ] || continue
        number=${intent##*/generation-}
        number=${number%.intent}
        [[ $number =~ ^[1-9][0-9]*$ ]] || return 1
        [ "$number" -le "$terminal" ] || return 1
        [ ! -L "$intent" ] && [ -f "$intent" ] || return 1
        [ ! -L "$SERVER_WORKDIR/generation-$number.complete" ] &&
            [ -f "$SERVER_WORKDIR/generation-$number.complete" ] || return 1
        count=$((count + 1))
    done
    [ "$count" = "$terminal" ] && [ ! -e "$SERVER_WORKDIR/backend.failed" ]
}

server_clear() {
    local anchor
    [ -n "$SERVER_WORKDIR" ] || return 0
    server_identity || return 1
    if [ "$SERVER_ARMED" = 1 ]; then
        server_resolved || { server_fallback; return 1; }
    fi
    server_identity || return 1
    anchor=/proc/$$/fd/$SERVER_FD
    # Delete contents through the retained directory inode, never a replaced path.
    (shopt -s dotglob nullglob; local -a entries=("$anchor"/*)
        [ "${#entries[@]}" = 0 ] || rm -rf -- "${entries[@]}") || return 1
    server_identity || return 1
    rmdir -- "$SERVER_WORKDIR" || return 1
    exec {SERVER_FD}<&- || return 1
    SERVER_WORKDIR=
    SERVER_ID=
    SERVER_FD=
    SERVER_ARMED=0
}

mode_start() {
    local pending=0 rc=0 err
    libpq18_ensure
    command -v go >/dev/null 2>&1 || fail_start "go is not installed"
    (cd "$REPO_ROOT" && go build -tags stuntgres_reduced_kdf \
        -o "$TARGET_DIR/stuntgres" ./cmd/stuntgres) \
        >"$TARGET_DIR/go-build.err" 2>&1 || {
            err=$(tail -n 5 "$TARGET_DIR/go-build.err" | tr '\n' ' ')
            fail_start "go build ./cmd/stuntgres failed: $err"
        }
    trap 'pending=1' INT TERM
    server_prepare || rc=1
    if [ "$rc" = 0 ]; then
        # Arm before any JVM can receive the directory property, even before launch.
        (umask 077; printf 'armed\n' >"$SERVER_WORKDIR/backend.intent") || rc=1
        (umask 077; printf 'closing\n' >"$SERVER_WORKDIR/backend.retiring") || rc=1
        if [ "$rc" = 0 ]; then
            SERVER_ARMED=1
            PROPS+=("-Dstuntgres.test.server.binary=$TARGET_DIR/stuntgres"
                "-Dstuntgres.test.server.workdir=$SERVER_WORKDIR"
                "-Dstuntgres.test.server.pool=$SERVER_POOL"
                "-Dstuntgres.test.host=127.0.0.1"
                "-Dstuntgres.test.user=stuntgres" "-Dstuntgres.test.password=stuntgres")
        fi
    fi
    # A trap still running inside mode_start has not handed authority to a consumer.
    trap 'if [ "${FUNCNAME[0]-}" = mode_start ]; then SERVER_ARMED=0; fi; interrupted' INT TERM
    if [ "$pending" != 0 ]; then
        SERVER_ARMED=0
        interrupted
    fi
    if [ "$rc" != 0 ]; then
        SERVER_ARMED=0
        fail_start "cannot prepare private server evidence: $SERVER_WORKDIR"
    fi
}

mode_stop() {
    local pending=0 failed=0
    trap 'pending=$((pending + 1))' INT TERM
    server_clear || failed=1
    trap interrupted INT TERM
    [ "$pending" -lt 2 ] || failed=1
    if [ "$failed" != 0 ]; then
        echo "run_mode: server cleanup uncertain; retained $SERVER_WORKDIR" >&2
        [ "$pending" = 0 ] || echo 'run_mode: interrupted during failed server cleanup' >&2
        exit 3
    fi
    [ "$pending" = 0 ] || interrupted
    return 0
}
