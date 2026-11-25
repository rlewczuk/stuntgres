# mode_native.sh - native mode: this driver through libspq, the engine in-process.
# Nothing is started; the test JVM creates a cluster per test class and drops it.

mode_start() {
    local library=$REPO_ROOT/build/libspq/lib/libspq.so
    [ -f "$library" ] ||
        fail_start "$library does not exist; build it with 'make libspq' in the repository root"
    PROPS+=("-Dstuntgres.test.native.shim=$TARGET_DIR/native/libstuntgres_jni.so"
        "-Dstuntgres.test.native.library=$library" "-Dstuntgres.test.native.prefix=SPQ")
}

mode_stop() {
    return 0
}
