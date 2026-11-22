#!/bin/bash
# build_test_natives.sh ARCH SOURCE...: the stand-in libraries of the loader tests.
# Every file of src/test/c is compiled into each stand-in (fakepq.c gives every function
# of the shim's table a weak body that returns 0; other files replace single ones).
# Under target/test-native/ it builds:
#   full/libstuntgres_jni.so + full/libspq.so      a complete directory for stuntgres.native.dir
#   noopt/libspq.so                                required functions only
#   broken/libspq.so                               two required functions missing
#   other/libspq.so                                a second complete copy (another inode)
# and, as class-path root target/test-native/resources/, the same pair as the jar carries
# it: META-INF/native/linux-ARCH/{libstuntgres_jni.so,libspq.so,natives.sha256}.
set -eu
arch=$1
shift
out=target/test-native
cc=${CC:-cc}
flags="-std=c11 -Wall -Wextra -Werror -fPIC -fvisibility=hidden -shared -Isrc/main/c -I${JAVA_HOME}/include -I${JAVA_HOME}/include/linux"
src="$*"
stamp=$out/stamp
fresh=1
for file in $src src/main/c/sjni.h target/native/libstuntgres_jni.so; do
    if [ ! -f "$stamp" ] || [ "$file" -nt "$stamp" ]; then
        fresh=0
    fi
done
if [ "$fresh" = 1 ]; then
    exit 0
fi
mkdir -p "$out/full" "$out/noopt" "$out/broken" "$out/other" \
    "$out/resources/META-INF/native/linux-$arch"
$cc $flags -DFAKE_PREFIX=SPQ -DFAKE_OPTIONAL -o "$out/full/libspq.so" $src
$cc $flags -DFAKE_PREFIX=SPQ -DFAKE_OPTIONAL -DFAKE_OTHER -o "$out/other/libspq.so" $src
$cc $flags -DFAKE_PREFIX=SPQ -o "$out/noopt/libspq.so" $src
$cc $flags -DFAKE_PREFIX=SPQ -DFAKE_OPTIONAL -DFAKE_BROKEN -o "$out/broken/libspq.so" $src
cp target/native/libstuntgres_jni.so "$out/full/"
cp target/native/libstuntgres_jni.so "$out/full/libspq.so" "$out/resources/META-INF/native/linux-$arch/"
(cd "$out/resources/META-INF/native/linux-$arch" && sha256sum -- *.so >natives.sha256)
touch "$stamp"
