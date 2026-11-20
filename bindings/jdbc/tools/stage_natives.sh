#!/bin/bash
# stage_natives.sh ARCH [LIBSPQ]: put the native files of the jar under
# target/native-resources/META-INF/native/linux-ARCH/ with their checksum list.
# stage_natives.sh --clean: remove the staged files and their copies under
# target/classes, so that later test runs do not see native files on the class path.
set -eu
if [ "$1" = --clean ]; then
    rm -rf target/native-resources target/classes/META-INF/native
    exit 0
fi
arch=$1
libspq=${2:-}
dir=target/native-resources/META-INF/native/linux-$arch
mkdir -p "$dir"
find "$dir" -type f -delete
if [ -f target/native/libstuntgres_jni.so ]; then
    cp target/native/libstuntgres_jni.so "$dir/"
fi
if [ -n "$libspq" ]; then
    cp "$libspq" "$dir/libspq.so"
fi
if ls "$dir" | grep -q '\.so$'; then
    (cd "$dir" && sha256sum -- *.so > natives.sha256)
fi
