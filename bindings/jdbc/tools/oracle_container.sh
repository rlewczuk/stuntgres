# oracle_container.sh - sourced; two invocation-local ownership slots, no sweeping.
ORACLE_IMAGE=$(cat "$TOOLS/oracle-image.txt")
ORACLE_LABEL=stuntgres.jdbc.pid
ORACLE_DB=stuntgres_reference
ORACLE_USER=stuntgres
ORACLE_PASSWORD=stuntgres
ORACLE_START_SECONDS=120
ORACLE_FACTS='180006|UTF8|C|C|100'
ORACLE_FACTS_SQL="SELECT current_setting('server_version_num'), current_setting('server_encoding'), datcollate, datctype, current_setting('max_prepared_transactions') FROM pg_database WHERE datname = current_database()"
if ! declare -F owned_prepare >/dev/null; then
    declare -A ORACLE=([state]=EMPTY [resolved]=0) LIBPQ18=([state]=EMPTY [resolved]=0)
fi
OWNED_SHARED='{{json .Config.Entrypoint}}|{{json .Config.User}}|'
OWNED_SHARED+='{{json .Config.WorkingDir}}|{{json .Config.ExposedPorts}}|'
OWNED_SHARED+='{{json .Config.Volumes}}'
OWNED_ENV='{{range .Config.Env}}{{println .}}{{end}}'
# Optional-key index requires Docker inspect's raw JSON map fallback.
# JSON arrays there are []interface {}; no other non-nil type is a collection.
OWNED_HOST='{{define "owned_optional_count"}}'
OWNED_HOST+='{{if eq (printf "%T" .) "<nil>"}}0'
OWNED_HOST+='{{else if eq (printf "%T" .) "[]interface {}"}}{{len .}}'
OWNED_HOST+='{{else}}invalid{{end}}{{end}}'
OWNED_HOST+='{{.HostConfig.AutoRemove}}|'
OWNED_HOST+='{{template "owned_optional_count" (index .HostConfig "Binds")}}|'
OWNED_HOST+='{{template "owned_optional_count" (index .HostConfig "Mounts")}}|'
OWNED_HOST+='{{template "owned_optional_count" (index .HostConfig "VolumesFrom")}}|'
OWNED_HOST+='{{.HostConfig.NetworkMode}}|{{.HostConfig.Privileged}}'
OWNED_PORTS='{{range $p, $b := .HostConfig.PortBindings}}{{$p}}:'
OWNED_PORTS+='{{range $b}}{{.HostIp}}:{{.HostPort}};{{end}}{{end}}'

owned_slot() {
    case ${1-} in ORACLE|LIBPQ18) return 0 ;; *) return 1 ;; esac
}

owned_prepare() {
    owned_slot "$1" || return 1
    local -n record=$1
    local purpose=$2 image=$3 dir image_id value paths
    local -a args
    [ "${record[state]}" = EMPTY ] && [ "$image" = "$ORACLE_IMAGE" ] || return 1
    case $1:$purpose in ORACLE:database|LIBPQ18:libpq18) ;; *) return 1 ;; esac
    dir=$(umask 077; mktemp -d "$TARGET_DIR/jdbc-owned-$$.XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX") ||
        return 1
    record[dir]=$dir
    record[state]=PREPARED
    record[nonce]=${dir##*/}
    record[purpose]=$purpose
    record[image]=$image
    record[cid]=$dir/cid
    record[id]=
    record[volumes]=
    record[name]=stuntgres-jdbc-$$
    [ "$purpose" = database ] || record[name]=stuntgres-jdbc-libpq18-${record[nonce]}
    if ! image_id=$(docker image inspect --format '{{.Id}}' "$image" 2>"$dir/prepare.err"); then
        docker image pull "$image" >"$dir/pull.out" 2>>"$dir/prepare.err" || return 1
        image_id=$(docker image inspect --format '{{.Id}}' "$image" 2>>"$dir/prepare.err") ||
            return 1
    fi
    [[ $image_id =~ ^sha256:[0-9a-f]{64}$ ]] || return 1
    record[image_id]=$image_id
    printf '%s\n' "$image_id" "$image" "/${record[name]}" "${record[nonce]}" "$purpose" \
        >"$dir/config" || return 1
    docker image inspect --format "$OWNED_SHARED" "$image" >>"$dir/config" \
        2>>"$dir/prepare.err" || return 1
    docker image inspect --format "$OWNED_ENV" "$image" >"$dir/image.env" \
        2>>"$dir/prepare.err" || return 1
    paths=$(docker image inspect --format \
        '{{range $p, $_ := .Config.Volumes}}{{println $p}}{{end}}' "$image" \
        2>>"$dir/prepare.err") || return 1
    printf '%s' "$paths" >"$dir/volume.paths" || return 1
    args=(container create --cidfile "${record[cid]}" --name "${record[name]}"
        --label "$ORACLE_LABEL=$$" --label "stuntgres.jdbc.intent=${record[nonce]}"
        --label "stuntgres.jdbc.kind=$purpose" --network bridge)
    if [ "$purpose" = database ]; then
        value='["-c","max_prepared_transactions=100","-c",'
        value+='"log_line_prefix=timeout-oracle|%p|%c|%e|","-c","track_commit_timestamp=off"]'
        printf '%s\n' "$value" >>"$dir/config" || return 1
        while IFS= read -r value; do
            case $value in
                POSTGRES_DB=*|POSTGRES_USER=*|POSTGRES_PASSWORD=*|POSTGRES_INITDB_ARGS=*)
                    continue ;;
            esac
            printf '%s\n' "$value" || return 1
        done <"$dir/image.env" >"$dir/expected.env" || return 1
        printf '%s\n' 'POSTGRES_DB=stuntgres_reference' 'POSTGRES_USER=stuntgres' \
            'POSTGRES_PASSWORD=stuntgres' 'POSTGRES_INITDB_ARGS=--locale=C --encoding=UTF8' \
            >>"$dir/expected.env" || return 1
        args+=(-e POSTGRES_DB=stuntgres_reference -e POSTGRES_USER=stuntgres
            -e POSTGRES_PASSWORD=stuntgres -e 'POSTGRES_INITDB_ARGS=--locale=C --encoding=UTF8'
            -p 127.0.0.1::5432 "$image" -c max_prepared_transactions=100
            -c 'log_line_prefix=timeout-oracle|%p|%c|%e|' -c track_commit_timestamp=off)
    else
        docker image inspect --format '{{json .Config.Cmd}}' "$image" >>"$dir/config" \
            2>>"$dir/prepare.err" || return 1
        cp "$dir/image.env" "$dir/expected.env" || return 1
        args+=("$image")
    fi
    printf '%s\n' 'false|0|0|0|bridge|false' >>"$dir/config" || return 1
    if [ "$purpose" = database ]; then
        printf '%s\n' '5432/tcp:127.0.0.1:;' >>"$dir/config" || return 1
    else
        printf '\n' >>"$dir/config" || return 1
    fi
    LC_ALL=C sort -o "$dir/expected.env" "$dir/expected.env" || return 1
    printf '%s\0' "${args[@]}" >"$dir/argv" || return 1
    printf '%s\n' "nonce=${record[nonce]}" "purpose=$purpose" "image=$image" \
        "image_id=$image_id" "name=${record[name]}" 'submissions=1' >"$dir/intent" || return 1
}

owned_authenticate() {
    owned_slot "$1" || return 1
    local -n record=$1
    local id=$2 dir=${record[dir]} format current paths= volumes=
    local path type volume rw driver mode
    [[ $id =~ ^[0-9a-f]{64}$ ]] || return 1
    current=$(docker image inspect --format '{{.Id}}' "${record[image]}" \
        2>>"$dir/auth.err") || return 1
    [ "$current" = "${record[image_id]}" ] || return 1
    format='{{.Id}}{{println}}{{.Image}}{{println}}{{.Config.Image}}{{println}}{{.Name}}'
    format+='{{println}}{{index .Config.Labels "stuntgres.jdbc.intent"}}'
    format+='{{println}}{{index .Config.Labels "stuntgres.jdbc.kind"}}{{println}}'
    format+="$OWNED_SHARED"'{{println}}{{json .Config.Cmd}}{{println}}'
    format+="$OWNED_HOST"'{{println}}'"$OWNED_PORTS"
    docker container inspect --format "$format" "$id" >"$dir/observed.config" \
        2>>"$dir/auth.err" || return 1
    { printf '%s\n' "$id" && cat "$dir/config"; } >"$dir/expected.config" || return 1
    cmp -s "$dir/expected.config" "$dir/observed.config" || return 1
    docker container inspect --format "$OWNED_ENV" "$id" >"$dir/observed.env" \
        2>>"$dir/auth.err" || return 1
    LC_ALL=C sort -o "$dir/observed.env" "$dir/observed.env" || return 1
    cmp -s "$dir/expected.env" "$dir/observed.env" || return 1
    format='{{range .Mounts}}{{.Destination}}|{{.Type}}|{{.Name}}|{{.RW}}|'
    format+='{{.Driver}}|{{.Mode}}{{println}}{{end}}'
    docker container inspect --format "$format" "$id" >"$dir/observed.mounts" \
        2>>"$dir/auth.err" || return 1
    while IFS='|' read -r path type volume rw driver mode; do
        [ -n "$path" ] || continue
        [ "$type|$rw|$driver|$mode" = 'volume|true|local|' ] || return 1
        [[ $volume =~ ^[0-9a-f]{64}$ ]] || return 1
        docker volume inspect "$volume" >"$dir/volume-$volume.json" \
            2>>"$dir/auth.err" || return 1
        paths+="${paths:+$'\n'}$path"
        volumes+="${volumes:+$'\n'}$volume"
    done <"$dir/observed.mounts"
    printf '%s' "$paths" >"$dir/observed.paths" || return 1
    LC_ALL=C sort -o "$dir/observed.paths" "$dir/observed.paths" || return 1
    LC_ALL=C sort -o "$dir/volume.paths" "$dir/volume.paths" || return 1
    cmp -s "$dir/volume.paths" "$dir/observed.paths" || return 1
    record[id]=$id
    record[volumes]=$volumes
    record[resolved]=1
    record[state]=OWNED
    printf '%s\n' "$id" >"$dir/authenticated.id" &&
        printf '%s' "$volumes" >"$dir/authenticated.volumes"
}

owned_reconcile() {
    owned_slot "$1" || return 1
    local -n record=$1
    local id= dir=${record[dir]} bytes
    [ "${record[resolved]}" = 0 ] || return 0
    record[state]=UNCERTAIN
    if [ -s "${record[cid]}" ]; then
        IFS= read -r -d '' id <"${record[cid]}" || :
        bytes=$(wc -c <"${record[cid]}") || return 1
        [ "$bytes" -eq "${#id}" ] || return 1
        id=${id%$'\n'}
        [[ $id =~ ^[0-9a-f]{64}$ ]] || return 1
    else
        docker container ls -aq --no-trunc \
            --filter "label=stuntgres.jdbc.intent=${record[nonce]}" \
            >"$dir/candidates" 2>>"$dir/auth.err" || return 1
        id=$(cat "$dir/candidates") || return 1
        [[ $id =~ ^[0-9a-f]{64}$ ]] || return 1
    fi
    owned_authenticate "$1" "$id"
}

owned_create() {
    owned_slot "$1" || return 1
    local -n record=$1
    local pending=0 rc resolved=0
    local -a args
    [ "${record[state]}" = PREPARED ] || return 1
    mapfile -d '' -t args <"${record[dir]}/argv" || return 1
    trap 'pending=1' INT TERM
    if ! printf '%s\n' SUBMITTED >"${record[dir]}/state"; then
        trap interrupted INT TERM
        [ "$pending" = 0 ] || interrupted
        return 1
    fi
    if [ "$pending" != 0 ]; then
        trap interrupted INT TERM
        interrupted
    fi
    record[state]=SUBMITTED
    if docker "${args[@]}" >"${record[dir]}/create.out" 2>"$TARGET_DIR/docker.err"; then
        rc=0
    else
        rc=$?
    fi
    record[create_status]=$rc
    printf '%s\n' "$rc" >"${record[dir]}/create.status" || rc=1
    cp "$TARGET_DIR/docker.err" "${record[dir]}/create.err" || rc=1
    owned_reconcile "$1" && resolved=1
    trap interrupted INT TERM
    [ "$pending" = 0 ] || interrupted
    [ "$rc" = 0 ] && [ "$resolved" = 1 ]
}

owned_stop() {
    owned_slot "$1" || return 1
    local -n record=$1
    local dir=${record[dir]-} remaining= volume failed=0
    [ "${record[state]}" != EMPTY ] || return 0
    if [ "${record[state]}" != PREPARED ] && [ "${record[state]}" != RETIRED ]; then
        if ! owned_reconcile "$1"; then
            echo "run_mode: cleanup uncertain: $1 intent=$dir id=${record[id]-unknown}" >&2
            return 1
        fi
        record[state]=UNCERTAIN
        if ! remaining=$(docker container ls -aq --no-trunc --filter "id=${record[id]}" \
            2>>"$dir/remove.err"); then
            failed=1
        elif [ "$remaining" = "${record[id]}" ]; then
            if ! docker container rm -f -v "${record[id]}" >"$dir/remove.out" \
                2>>"$dir/remove.err"; then
                echo "run_mode: removal error; reconciling $1 id=${record[id]} intent=$dir" >&2
            fi
            remaining=$(docker container ls -aq --no-trunc --filter "id=${record[id]}" \
                2>>"$dir/remove.err") || failed=1
            [ -z "$remaining" ] || failed=1
        elif [ -n "$remaining" ]; then
            failed=1
        fi
        while IFS= read -r volume; do
            [ -n "$volume" ] || continue
            remaining=$(docker volume ls --format '{{.Name}}' --filter "name=^$volume$" \
                2>>"$dir/remove.err") || failed=1
            [ -z "$remaining" ] || failed=1
        done <<<"${record[volumes]}"
        if [ "$failed" != 0 ]; then
            echo "run_mode: cleanup failed: $1 intent=$dir id=${record[id]}" >&2
            return 1
        fi
    fi
    record[state]=RETIRED
    if ! rm -rf -- "$dir"; then
        echo "run_mode: cleanup failed: $1 private record=$dir" >&2
        return 1
    fi
    record=([state]=EMPTY [resolved]=0)
}

owned_stop_all() {
    local slot pending=0 failed=0
    trap 'pending=1' INT TERM
    for slot in "$@"; do
        owned_stop "$slot" || failed=1
    done
    trap interrupted INT TERM
    if [ "$failed" != 0 ]; then
        [ "$pending" = 0 ] || echo 'run_mode: interrupted during failed cleanup' >&2
        return 1
    fi
    [ "$pending" = 0 ] || interrupted
}

container_start() {
    local err=$TARGET_DIR/docker.err deadline facts port
    command -v docker >/dev/null 2>&1 || fail_start "docker is not installed"
    owned_prepare ORACLE database "$ORACLE_IMAGE" || fail_start \
        "docker run failed: cannot prepare ownership $(cat \
            "${ORACLE[dir]-$TARGET_DIR}/prepare.err" 2>/dev/null)"
    owned_create ORACLE || fail_start "docker run failed: $(tr '\n' ' ' <"$err")"
    docker start "${ORACLE[id]}" >/dev/null 2>"$err" ||
        fail_start "docker run failed: $(tr '\n' ' ' <"$err")"
    deadline=$((SECONDS + ORACLE_START_SECONDS))
    until docker exec "${ORACLE[id]}" pg_isready -q -h 127.0.0.1 -U "$ORACLE_USER" \
        -d "$ORACLE_DB" >/dev/null 2>&1; do
        [ "$SECONDS" -lt "$deadline" ] ||
            fail_start "the PostgreSQL container was not ready in $ORACLE_START_SECONDS s"
        sleep 0.1
    done
    facts=$(docker exec "${ORACLE[id]}" psql -X -At -h 127.0.0.1 -U "$ORACLE_USER" \
        -d "$ORACLE_DB" -c "$ORACLE_FACTS_SQL" 2>"$err") ||
        fail_start "cannot query the container: $(tr '\n' ' ' <"$err")"
    [ "$facts" = "$ORACLE_FACTS" ] ||
        fail_start "the container reports $facts, expected $ORACLE_FACTS"
    port=$(docker port "${ORACLE[id]}" 5432/tcp | head -n 1 | sed 's/.*://')
    [ -n "$port" ] || fail_start "the container publishes no port"
    PROPS+=("-Dstuntgres.test.host=127.0.0.1" "-Dstuntgres.test.port=$port"
        "-Dstuntgres.test.user=$ORACLE_USER" "-Dstuntgres.test.password=$ORACLE_PASSWORD"
        "-Dstuntgres.test.database=$ORACLE_DB")
}

container_stop() {
    owned_stop_all ORACLE
}
