#!/bin/bash
# check_jni.sh HEADER_DIR SHIM: declared JNI methods and, only with PqLibrary.load0,
# the exact private ordinary-C loader broker are the only permitted exports.
set -eu
export LC_ALL=C
headers=$1
shim=$2
declared=$(cat "$headers"/*.h 2>/dev/null | grep -oE 'JNICALL Java_[A-Za-z0-9_]+' | awk '{print $2}' | sort -u)
defined=$(nm -D --defined-only "$shim" | awk '{print $3}' | sort -u)
broker=stuntgres_jni_load_broker_v1
required=$declared
if printf '%s\n' "$declared" | grep -qx Java_org_stuntgres_pq_PqLibrary_load0; then
    required=$(printf '%s\n%s\n' "$declared" "$broker" | sort -u)
fi
missing=$(comm -23 <(echo "$required") <(echo "$defined") | grep -v '^$' || true)
extra=$(comm -13 <(printf '%s\nJNI_OnLoad\n' "$required" | sort -u) <(echo "$defined") | grep -v '^$' || true)
status=0
if [ -n "$missing" ]; then
    echo "check_jni: native methods without a C function in $shim:" >&2
    echo "$missing" | sed 's/^/  /' >&2
    status=1
fi
if [ -n "$extra" ]; then
    echo "check_jni: symbols exported by $shim that no Java class declares:" >&2
    echo "$extra" | sed 's/^/  /' >&2
    status=1
fi
if printf '%s\n' "$required" | grep -qx "$broker"; then
    kind=$(readelf --dyn-syms --wide "$shim" |
        awk -v name="$broker" '$8 == name && $7 != "UND" { print $4, $5, $6 }')
    if [ "$kind" != "FUNC GLOBAL DEFAULT" ]; then
        echo "check_jni: $broker must be one ordinary GLOBAL DEFAULT FUNC in $shim" >&2
        status=1
    fi
fi
exit $status
