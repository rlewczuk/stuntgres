# Build and test the stuntgres JDBC driver (bindings/jdbc).
#
#   make -C bindings/jdbc check MODE=<unit|reference|oracle|server|native> [TEST=<selector>]
#   make -C bindings/jdbc compile | shim | jar [LIBSPQ=<path of libspq.so>] | clean
#
# This file is complete: parts add Java, C and script files, never Makefile lines.
# Sources are found by wildcard; the harness scripts under tools/ are run by name.

SHELL := /bin/bash
.SHELLFLAGS := -eu -o pipefail -c
.DELETE_ON_ERROR:

MODE ?= unit
TEST ?=
LIBSPQ ?=
MVN ?= mvn
CC ?= cc

# The JDK: JAVA_HOME when set, otherwise the one that owns the java on PATH.
ifeq ($(origin JAVA_HOME),undefined)
JAVA_HOME := $(shell j=$$(command -v java) && dirname "$$(dirname "$$(readlink -f "$$j")")")
endif
export JAVA_HOME

MVN_FLAGS := -o -B -Dstyle.color=never -Dorg.slf4j.simpleLogger.defaultLogLevel=warn \
	-Dstuntgres.jdk.home=$(JAVA_HOME)
ARCH := $(shell uname -m)
JNI_HEADERS := target/jni
SHIM := target/native/libstuntgres_jni.so
C_SOURCES := $(sort $(wildcard src/main/c/*.c))
C_HEADERS := $(wildcard src/main/c/*.h)
TEST_C_SOURCES := $(sort $(wildcard src/test/c/*.c))
JAVA_SOURCES := $(shell find src/main/java -name '*.java' 2>/dev/null)
RESOURCES := $(shell find src/main/resources src/main/resources-filtered -type f 2>/dev/null)
CFLAGS_SHIM := -std=c11 -D_GNU_SOURCE -O2 -g -Wall -Wextra -Werror -fPIC -fvisibility=hidden \
	-I$(JAVA_HOME)/include -I$(JAVA_HOME)/include/linux -I$(JNI_HEADERS) -Isrc/main/c
NATIVE_RESOURCES := target/native-resources/META-INF/native/linux-$(ARCH)

.PHONY: jdk compile shim test-natives check jar clean

# Fail early with a clear message when the JDK is missing or older than 17.
jdk:
	@tools/check_jdk.sh "$(JAVA_HOME)"

# Java classes of the driver and the JNI headers (javac -h) under target/jni.
compile: jdk target/compile.stamp

target/compile.stamp: pom.xml $(JAVA_SOURCES) $(RESOURCES)
	$(MVN) $(MVN_FLAGS) compile
	@mkdir -p $(JNI_HEADERS) && touch $@

# The shim. Without C sources (the skeleton) there is nothing to build.
shim: compile $(if $(C_SOURCES),$(SHIM))

$(SHIM): $(C_SOURCES) $(C_HEADERS) target/compile.stamp tools/check_jni.sh
	@mkdir -p $(dir $@)
	$(CC) $(CFLAGS_SHIM) -shared -Wl,--no-undefined -Wl,-soname,libstuntgres_jni.so \
		-o $@ $(C_SOURCES) -ldl -lpthread
	tools/check_jni.sh $(JNI_HEADERS) $@

# Stand-in libraries of the tests, built from src/test/c by the script that the
# owner of those sources provides.
test-natives: shim
	@if [ -n "$(TEST_C_SOURCES)" ]; then \
		CC="$(CC)" tools/build_test_natives.sh "$(ARCH)" $(TEST_C_SOURCES); fi

# Run the tests of one mode. tools/run_mode.sh starts what the mode needs, runs
# Maven with the facts as system properties and removes what it started.
check: shim test-natives
	tools/run_mode.sh "$(MODE)" "$(TEST)" -- $(MVN) $(MVN_FLAGS) test

# The jar with the native files of this platform under META-INF/native/linux-<arch>/.
# LIBSPQ names the libspq.so to include; without it the jar carries only the shim.
jar: shim
	@tools/stage_natives.sh "$(ARCH)" "$(LIBSPQ)"
	$(MVN) $(MVN_FLAGS) package -DskipTests
	@tools/stage_natives.sh --clean

clean:
	rm -rf target
