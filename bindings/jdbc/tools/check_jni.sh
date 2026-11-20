#!/bin/bash
# check_jni.sh HEADER_DIR SHIM: every native method that javac declared (the generated
# headers) is defined by the shim, and the shim exports nothing else.
set -eu
headers=$1
shim=$2
declared=$(cat "$headers"/*.h 2>/dev/null | grep -oE 'JNICALL Java_[A-Za-z0-9_]+' | awk '{print $2}' | sort -u)
defined=$(nm -D --defined-only "$shim" | awk '{print $3}' | sort -u)
missing=$(comm -23 <(echo "$declared") <(echo "$defined") | grep -v '^$' || true)
extra=$(comm -13 <(printf '%s\nJNI_OnLoad\n' "$declared" | sort -u) <(echo "$defined") | grep -v '^$' || true)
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
exit $status
