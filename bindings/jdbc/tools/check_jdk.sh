#!/bin/bash
# check_jdk.sh JAVA_HOME: exit 0 when JAVA_HOME holds a JDK 17 or newer.
set -eu
home=${1:-}
if [ -z "$home" ] || [ ! -x "$home/bin/javac" ] || [ ! -f "$home/include/jni.h" ]; then
    echo "bindings/jdbc: no JDK found: set JAVA_HOME to a JDK 17 or newer (JAVA_HOME='$home')" >&2
    exit 1
fi
version=$("$home/bin/javac" -version 2>&1 | awk '{print $2}')
major=${version%%.*}
if ! [ "$major" -ge 17 ] 2>/dev/null; then
    echo "bindings/jdbc: JDK 17 or newer is required; $home is version $version" >&2
    exit 1
fi
