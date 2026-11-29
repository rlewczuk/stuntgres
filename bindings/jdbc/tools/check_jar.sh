#!/bin/bash
# check_jar.sh JAR ARCH [--with-libspq]: check the layout of the JDBC jar against
# JDBC-FEATURES 13.1 with unzip. Reads only; success is silent, exit 0. Each missing
# entry prints one line on stderr and the exit status becomes 1; wrong usage exits 2.
set -eu
export LC_ALL=C

usage() {
    echo "check_jar: usage: check_jar.sh JAR ARCH [--with-libspq]" >&2
    exit 2
}

if [ $# -lt 2 ] || [ $# -gt 3 ]; then
    usage
fi
jar=$1
arch=$2
with_libspq=0
if [ $# -eq 3 ]; then
    if [ "$3" != --with-libspq ]; then
        usage
    fi
    with_libspq=1
fi
case $arch in
    '' | */* | *..*)
        usage
        ;;
esac

if ! listing=$(unzip -l "$jar" 2>/dev/null); then
    echo "check_jar: cannot read $jar" >&2
    exit 1
fi

status=0
missing() {
    echo "check_jar: $1" >&2
    status=1
}

has_entry() {
    printf '%s\n' "$listing" | awk -v want="$1" '
        $NF == want { found = 1 }
        END { exit(found ? 0 : 1) }
    '
}

has_classes() {
    printf '%s\n' "$listing" | awk '
        $NF ~ /^org\/stuntgres\/.*[.]class$/ { found = 1 }
        END { exit(found ? 0 : 1) }
    '
}

content() {
    unzip -p "$jar" "$1" 2>/dev/null | tr -d '\r'
}

manifest=META-INF/MANIFEST.MF
properties=org/stuntgres/version.properties
native=META-INF/native/linux-$arch
checksums=$native/natives.sha256

if ! has_classes; then
    missing "missing classes under org/stuntgres/"
fi
if ! has_entry META-INF/services/java.sql.Driver; then
    missing "missing META-INF/services/java.sql.Driver"
fi
if ! has_entry "$properties"; then
    missing "missing $properties"
elif ! content "$properties" | grep -Eq '^version=[^[:space:]]'; then
    missing "$properties has no version= value"
fi
if ! has_entry "$manifest"; then
    missing "missing $manifest"
else
    manifest_text=$(content "$manifest")
    if ! printf '%s\n' "$manifest_text" |
            grep -Eq '^Automatic-Module-Name: org[.]stuntgres[.]jdbc$'; then
        missing "$manifest has no Automatic-Module-Name: org.stuntgres.jdbc"
    fi
    if ! printf '%s\n' "$manifest_text" |
            grep -Eq '^Implementation-Version: [^[:space:]]'; then
        missing "$manifest has no Implementation-Version"
    fi
fi
if ! has_entry "$native/libstuntgres_jni.so"; then
    missing "missing $native/libstuntgres_jni.so"
fi
if ! has_entry "$checksums"; then
    missing "missing $checksums"
else
    sums=$(content "$checksums")
    if ! printf '%s\n' "$sums" |
            grep -Eq '^[0-9a-f]{64} +libstuntgres_jni[.]so$'; then
        missing "natives.sha256 does not name libstuntgres_jni.so"
    fi
fi
if [ "$with_libspq" -eq 1 ]; then
    if ! has_entry "$native/libspq.so"; then
        missing "missing $native/libspq.so"
    fi
    if has_entry "$checksums"; then
        if ! printf '%s\n' "$sums" |
                grep -Eq '^[0-9a-f]{64} +libspq[.]so$'; then
            missing "natives.sha256 does not name libspq.so"
        fi
    fi
fi
exit "$status"