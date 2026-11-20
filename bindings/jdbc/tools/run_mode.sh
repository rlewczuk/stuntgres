#!/bin/bash
# run_mode.sh MODE SELECTOR -- COMMAND...
#
# Runs the test command (Maven) for one mode. For a database mode it sources
# tools/mode_MODE.sh, which starts what the mode needs and names the facts the tests
# read as system properties; whatever was started is removed when this script ends:
# after a pass, a failure, Ctrl-C and SIGTERM. The command runs in the foreground, so
# a signal sent to the process group reaches it directly; the shell runs its own trap
# as soon as the command has ended.
#
# A mode file defines two functions:
#   mode_start   start the backend; append "-Dname=value" words to the array PROPS;
#                on failure print the reason with fail_start
#   mode_stop    remove everything mode_start created; safe to call twice
#
# Exit status: that of the command; 2 wrong usage; 3 the mode could not start;
# 4 a selector was given and no test ran; 130 interrupted.
set -u

usage() {
    echo "usage: run_mode.sh <unit|reference|oracle|server|native> <selector> -- <command>..." >&2
    exit 2
}

[ $# -ge 4 ] || usage
MODE=$1
SELECTOR=$2
[ "$3" = "--" ] || usage
shift 3

TOOLS=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
JDBC_DIR=$(dirname "$TOOLS")
# The repository root; a caller may preset REPO_ROOT (the design's scratch runs did).
: "${REPO_ROOT:=$(cd "$JDBC_DIR/../.." && pwd)}"
TARGET_DIR=$JDBC_DIR/target
export TOOLS JDBC_DIR REPO_ROOT TARGET_DIR MODE

case $MODE in
    unit | reference | oracle | server | native) ;;
    *) usage ;;
esac

fail_start() {
    echo "run_mode: cannot start $MODE mode: $*" >&2
    exit 3
}

# A real libpq and the loader read nothing from the caller's environment.
for name in $(compgen -e); do
    case $name in
        PG* | STUNTGRES_*) unset "$name" ;;
    esac
done

PROPS=("-Dstuntgres.test.mode=$MODE" "-Dstuntgres.test.reporoot=$REPO_ROOT")
if [ -n "$SELECTOR" ]; then
    PROPS+=("-Dtest=$SELECTOR")
fi

mode_start() { :; }
mode_stop() { :; }

STOPPED=0
cleanup() {
    if [ "$STOPPED" = 0 ]; then
        STOPPED=1
        mode_stop
    fi
}
interrupted() {
    trap - INT TERM
    echo "run_mode: interrupted" >&2
    cleanup
    exit 130
}
trap cleanup EXIT
trap interrupted INT TERM

if [ "$MODE" != unit ]; then
    [ -f "$TOOLS/mode_$MODE.sh" ] || fail_start "tools/mode_$MODE.sh does not exist yet"
    mkdir -p "$TARGET_DIR"
    # shellcheck source=/dev/null
    . "$TOOLS/mode_$MODE.sh"
    mode_start
fi

rm -f "$TARGET_DIR"/surefire-reports/TEST-*.xml
"$@" "${PROPS[@]}"
status=$?

# One summary line from the Surefire reports.
tests=0 failures=0 errors=0 skipped=0
for report in "$TARGET_DIR"/surefire-reports/TEST-*.xml; do
    [ -f "$report" ] || continue
    line=$(grep -m1 '<testsuite ' "$report")
    count() { echo "$line" | sed -n "s/.* $1=\"\([0-9]*\)\".*/\1/p"; }
    tests=$((tests + $(count tests)))
    failures=$((failures + $(count failures)))
    errors=$((errors + $(count errors)))
    skipped=$((skipped + $(count skipped)))
done
echo "stuntgres-jdbc: mode=$MODE tests=$tests failures=$failures errors=$errors skipped=$skipped"
cleanup
if [ "$status" = 0 ] && [ -n "$SELECTOR" ] && [ "$tests" = 0 ]; then
    echo "run_mode: no test of $MODE mode matches TEST=$SELECTOR" >&2
    exit 4
fi
exit "$status"
