# libpq18.sh - sourced by mode_oracle.sh and mode_server.sh.
# libpq 18 for the modes that test the driver through a real libpq: the library of
# the pinned image and the two libraries it needs that Ubuntu 24.04 lacks, copied to
# target/libpq18. Nothing is installed and no search path is changed: the loader
# opens the three files by absolute path, dependencies first.

if ! declare -F owned_prepare >/dev/null; then
    . "$TOOLS/oracle_container.sh"
fi
LIBPQ18_FILES="liblber-2.5.so.0 libldap-2.5.so.0 libpq.so.5.18"

libpq18_stop() {
    owned_stop_all LIBPQ18
}

libpq18_exit() {
    local incoming=$? failed=0
    trap - EXIT
    libpq18_stop || failed=1
    cleanup || failed=1
    [ "$failed" = 0 ] || exit 3
    exit "$incoming"
}
trap libpq18_exit EXIT

# Copy the files unless target/libpq18/image.txt names the pinned image already,
# then append the loader's test-seam properties to PROPS.
libpq18_ensure() {
    local image dest stamp triplet file list=""
    image=$(cat "$TOOLS/oracle-image.txt")
    dest=$TARGET_DIR/libpq18
    stamp=$dest/image.txt
    case $(uname -m) in
        x86_64) triplet=x86_64-linux-gnu ;;
        aarch64) triplet=aarch64-linux-gnu ;;
        *) fail_start "no libpq 18 for $(uname -m)" ;;
    esac
    if [ ! -f "$stamp" ] || [ "$(cat "$stamp")" != "$image" ]; then
        command -v docker >/dev/null 2>&1 || fail_start "docker is not installed"
        mkdir -p "$dest"
        owned_prepare LIBPQ18 libpq18 "$image" || fail_start \
            "docker create failed: cannot prepare ownership $(cat \
                "${LIBPQ18[dir]-$TARGET_DIR}/prepare.err" 2>/dev/null)"
        owned_create LIBPQ18 ||
            fail_start "docker create failed: $(tr '\n' ' ' <"$TARGET_DIR/docker.err")"
        for file in $LIBPQ18_FILES; do
            docker cp -L "${LIBPQ18[id]}:/usr/lib/$triplet/$file" "$dest/$file" \
                >/dev/null 2>&1 || fail_start "cannot copy $file out of the image"
        done
        libpq18_stop || fail_start "cannot remove the libpq 18 extraction container"
        printf '%s' "$image" >"$stamp"
    fi
    for file in $LIBPQ18_FILES; do
        list=$list${list:+:}$dest/$file
    done
    # A real libpq reads the password file; point it at an empty private one.
    (umask 077 && : >"$TARGET_DIR/pgpass")
    export PGPASSFILE=$TARGET_DIR/pgpass
    PROPS+=("-Dstuntgres.test.native.shim=$TARGET_DIR/native/libstuntgres_jni.so"
        "-Dstuntgres.test.native.library=$list" "-Dstuntgres.test.native.prefix=PQ")
}
