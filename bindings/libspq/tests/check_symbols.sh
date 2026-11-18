#!/bin/sh
# Usage: check_symbols.sh <libspq.so> <include-dir>
# Fails when the shared library exports a symbol outside the libspq namespace
# or one that no public header declares.
set -eu
lib=$1
inc=$2
syms=$(nm -D --defined-only "$lib" | awk '{print $NF}')
status=0
for s in $syms; do
	case $s in
	SPQ* | spg_*) ;;
	*)
		echo "check_symbols: unexpected exported symbol: $s" >&2
		status=1
		continue
		;;
	esac
	if ! grep -qw -- "$s" "$inc"/*.h; then
		echo "check_symbols: exported but not declared in a public header: $s" >&2
		status=1
	fi
done
[ -n "$syms" ] || { echo "check_symbols: no exported symbols in $lib" >&2; status=1; }
exit $status
