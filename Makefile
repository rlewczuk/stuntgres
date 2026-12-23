.PHONY: generate build fmtcheck quickcheck racecheck finalcheck refcheck check bench deps libspq libspq-check cpython cpython-check jdbc jdbc-check jdbc-install \
	samples-check sample-simple sample-gorm sample-python sample-spring sample-spring-jpa samples-postgres-check

# Library packages (including pgserver) may list only stuntgres/... paths;
# cmd/stuntgres may also use cobra, viper and their dependencies.
LIST_DEPS = go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}'

# Only check accepts options. Require a selector to avoid accidental broad runs.
RUN ?=
REFERENCE ?= 0
RACE ?= 0
# Package concurrency for quickcheck; empty keeps Go's default.
QUICKCHECK_P ?=

# Regenerate checked-in parser and Unicode tables after generator/input changes.
generate:
	go generate ./internal/parser
	go run ./internal/sqltype/unicode16/generate -source ./internal/sqltype/unicode16/data -output ./internal/sqltype/unicode16/tables_generated.go -case-output ./internal/sqltype/unicode16/case_tables_generated.go -assigned-output ./internal/sqltype/unicode16/assigned_tables_generated.go -regex-output ./internal/sqltype/unicode16/regex_tables_generated.go

# Compile production packages.
build:
	go build ./...

fmtcheck:
	@python3 scripts/fmtcheck

# Slowest test packages, largest CPU first. go test starts packages in
# command-line order and ./... is alphabetical, so heavy reference packages late
# in the alphabet would start last and form the tail of the run. Naming them
# first only changes scheduling: ./... still lists every package, go test drops
# the duplicates, and an entry without tests is skipped. Refresh the list from
# scripts/perf_suite_report (see docs/DEVELOPMENT.md, Performance tools).
QUICKCHECK_FIRST = \
	reference/extensions \
	reference/indexes \
	reference/extension_types \
	reference/type_resolution \
	reference/extension_xml2 \
	reference/extension_ownership \
	internal/engine/core \
	reference/catalog_privileges \
	reference/alter \
	reference/operators \
	reference/information_schema \
	reference/ddl \
	reference/object_grants \
	reference/tables \
	reference/views
QUICKCHECK_PACKAGES = $(foreach d,$(QUICKCHECK_FIRST),$(if $(wildcard $(d)/*_test.go),./$(d))) ./...

# Full-project verification: uncached units, legacy smoke and quick reference tests.
# Fixed quick mode; use check for development selections, not this target.
# -timeout=0 disables Go's implicit deadline; callers own command timeouts.
# -ldflags=-w omits DWARF from throwaway test binaries (pclntab keeps stack/pprof);
# measured link on internal/engine/core: 1.96s -> 1.39s, 136 MB -> 110 MB.
# QUICKCHECK_P caps package concurrency; empty keeps Go's host-aware default.
# scripts/test_memory fails a package whose peak memory exceeds its limit.
quickcheck: fmtcheck
	go generate ./internal/parser
	go run ./internal/sqltype/unicode16/generate -source ./internal/sqltype/unicode16/data -output ./internal/sqltype/unicode16/tables_generated.go -case-output ./internal/sqltype/unicode16/case_tables_generated.go -assigned-output ./internal/sqltype/unicode16/assigned_tables_generated.go -regex-output ./internal/sqltype/unicode16/regex_tables_generated.go
	go test -count=1 -timeout=0 -ldflags=-w -exec '$(CURDIR)/scripts/test_memory' $(if $(QUICKCHECK_P),-p $(QUICKCHECK_P),) $(QUICKCHECK_PACKAGES)

# Full quick-mode suite with the race detector; no PostgreSQL container.
racecheck:
	go generate ./internal/parser
	go run ./internal/sqltype/unicode16/generate -source ./internal/sqltype/unicode16/data -output ./internal/sqltype/unicode16/tables_generated.go -case-output ./internal/sqltype/unicode16/case_tables_generated.go -assigned-output ./internal/sqltype/unicode16/assigned_tables_generated.go -regex-output ./internal/sqltype/unicode16/regex_tables_generated.go
	go test -count=1 -timeout=0 -race ./...

# Post-integration gates: startup benchmarks, deps.
finalcheck:
	go generate ./internal/parser
	go run ./internal/sqltype/unicode16/generate -source ./internal/sqltype/unicode16/data -output ./internal/sqltype/unicode16/tables_generated.go -case-output ./internal/sqltype/unicode16/case_tables_generated.go -assigned-output ./internal/sqltype/unicode16/assigned_tables_generated.go -regex-output ./internal/sqltype/unicode16/regex_tables_generated.go
	go test -timeout=0 -run '^$$' -bench '^BenchmarkOpenDatabase$$' -benchmem -count=5 .
	$(LIST_DEPS) . ./dual ./pgserver/... ./internal/... ./bindings/...
	$(LIST_DEPS) -tags libspq ./bindings/...
	$(LIST_DEPS) ./cmd/... | grep -v '^stuntgres'

# Race check suite. This is very slow test, DO NOT run it unless explicitly instructed to do so.
race:
	go test -count=1 -timeout=0 -race -tags noservertests ./...


# Human-only complete real PostgreSQL reference suite. Agents MUST NEVER call this
# target under any circumstances: it is too slow. Use selected check REFERENCE=1.
refcheck:
	go generate ./internal/parser
	go run ./internal/sqltype/unicode16/generate -source ./internal/sqltype/unicode16/data -output ./internal/sqltype/unicode16/tables_generated.go -case-output ./internal/sqltype/unicode16/case_tables_generated.go -assigned-output ./internal/sqltype/unicode16/assigned_tables_generated.go -regex-output ./internal/sqltype/unicode16/regex_tables_generated.go
	packages=$$(go run ./reference/cmd/checkpackages '.*') && go test -count=1 -timeout=0 -p 8 -tags reference $$packages -args -reference=true

# Development ONLY: individual tests or small selected sets, never broad/package
# checks. RUN is required; REFERENCE=1 enables real PostgreSQL, RACE=1 enables race.
# Real mode discovers tagged test names without execution and gives each serial
# package its own go-test parent/session; subtest selectors retain all packages.
check:
	$(if $(strip $(RUN)),,$(error check requires RUN selecting individual tests or a small test set))
	go generate ./internal/parser
	go run ./internal/sqltype/unicode16/generate -source ./internal/sqltype/unicode16/data -output ./internal/sqltype/unicode16/tables_generated.go -case-output ./internal/sqltype/unicode16/case_tables_generated.go -assigned-output ./internal/sqltype/unicode16/assigned_tables_generated.go -regex-output ./internal/sqltype/unicode16/regex_tables_generated.go
ifeq ($(REFERENCE),1)
	packages=$$(go run ./reference/cmd/checkpackages '$(RUN)') && { \
		status=0; \
		for package in $$packages; do \
			go test -count=1 -timeout=0 -run '$(RUN)' $(if $(filter 1,$(RACE)),-race) -p 1 -tags reference "$$package" -args -reference=true || status=$$?; \
		done; \
		exit $$status; \
	}
else
	go test -count=1 -timeout=0 -run '$(RUN)' $(if $(filter 1,$(RACE)),-race) ./...
endif

# Measure fresh-engine Ping/Close startup: five runs with allocation counts.
bench:
	go test -timeout=0 -run '^$$' -bench '^BenchmarkOpenDatabase$$' -benchmem -count=5 .

# List non-standard production dependencies of the library and of cmd/stuntgres,
# excluding reference test support.
deps:
	$(LIST_DEPS) . ./dual ./pgserver/... ./internal/... ./bindings/...
	$(LIST_DEPS) -tags libspq ./bindings/...
	$(LIST_DEPS) ./cmd/... | grep -v '^stuntgres'

# libspq: C bindings over the embedded engine (docs/LIBSPQ.md). These targets need
# cgo and a C compiler; libspq-check also needs g++. They are not part of quickcheck.
LIBSPQ_OUT = build/libspq
LIBSPQ_SRC = bindings/libspq
LIBSPQ_TESTS = $(LIBSPQ_SRC)/tests
LIBSPQ_LDFLAGS = -extldflags=-Wl,--version-script=$(CURDIR)/$(LIBSPQ_SRC)/exports.map,-soname,libspq.so
LIBSPQ_TEST_OBJS = $(patsubst $(LIBSPQ_TESTS)/%.cpp,$(LIBSPQ_OUT)/obj/%.o,$(wildcard $(LIBSPQ_TESTS)/*.cpp))

# Build the shared library, the static archive and the public headers.
libspq:
	mkdir -p $(LIBSPQ_OUT)/lib $(LIBSPQ_OUT)/include
	CGO_ENABLED=1 go build -tags libspq -buildmode=c-shared -ldflags='$(LIBSPQ_LDFLAGS)' -o $(LIBSPQ_OUT)/lib/libspq.so ./$(LIBSPQ_SRC)
	CGO_ENABLED=1 go build -tags libspq -buildmode=c-archive -o $(LIBSPQ_OUT)/lib/libspq.a ./$(LIBSPQ_SRC)
	rm -f $(LIBSPQ_OUT)/lib/libspq.h
	cp $(LIBSPQ_SRC)/include/*.h $(LIBSPQ_OUT)/include/

$(LIBSPQ_OUT)/obj/%.o: $(LIBSPQ_TESTS)/%.cpp $(wildcard $(LIBSPQ_TESTS)/*.h) $(wildcard $(LIBSPQ_SRC)/include/*.h)
	mkdir -p $(LIBSPQ_OUT)/obj
	g++ -std=c++17 -Wall -Wextra -Werror -I $(LIBSPQ_SRC)/include -I $(LIBSPQ_TESTS) -I $(LIBSPQ_TESTS)/third_party -c $< -o $@

# Build the library and run its C and C++ tests.
libspq-check: libspq $(LIBSPQ_TEST_OBJS)
	sh $(LIBSPQ_TESTS)/check_symbols.sh $(LIBSPQ_OUT)/lib/libspq.so $(LIBSPQ_OUT)/include
	for f in $(LIBSPQ_TESTS)/syntax/*.c; do cc -std=c11 -pedantic -Wall -Wextra -Werror -I $(LIBSPQ_OUT)/include -fsyntax-only $$f || exit 1; done
	cc -shared -fPIC -o $(LIBSPQ_OUT)/obj/libpqstub.so $(LIBSPQ_TESTS)/coexist/pqstub.c
	cc -std=c11 -Wall -Wextra -Werror -I $(LIBSPQ_OUT)/include $(LIBSPQ_TESTS)/coexist/coexist.c -L $(LIBSPQ_OUT)/obj -lpqstub -L $(LIBSPQ_OUT)/lib -lspq -Wl,-rpath,$(CURDIR)/$(LIBSPQ_OUT)/obj -Wl,-rpath,$(CURDIR)/$(LIBSPQ_OUT)/lib -o $(LIBSPQ_OUT)/obj/coexist
	$(LIBSPQ_OUT)/obj/coexist
	g++ $(LIBSPQ_TEST_OBJS) -L $(LIBSPQ_OUT)/lib -lspq -lpthread -Wl,-rpath,$(CURDIR)/$(LIBSPQ_OUT)/lib -o $(LIBSPQ_OUT)/spq_tests
	$(LIBSPQ_OUT)/spq_tests

# cpython: the Python DB-API binding (docs/CPYTHON.md). These targets need python3
# (3.10 or newer) and what libspq needs. They are not part of quickcheck.
# cpython-check also takes REFERENCE=1 (adds oracle mode; needs Docker) and SERVER=1
# (adds server mode; builds cmd/stuntgres).
PYTHON ?= python3
SERVER ?= 0
CPYTHON_SRC = bindings/cpython
CPYTHON_OUT = build/cpython
CPYTHON_SITE = $(CPYTHON_OUT)/site
CPYTHON_RUN = $(PYTHON) -W error $(CPYTHON_SRC)/tools/runinstalled.py $(CPYTHON_SITE)

# Build the wheel that carries libspq.so.
cpython: libspq
	$(PYTHON) $(CPYTHON_SRC)/tools/build_wheel.py --libspq $(LIBSPQ_OUT)/lib/libspq.so --out $(CPYTHON_OUT)/dist

# Build the wheel, unpack it into a scratch directory and test the unpacked package.
cpython-check: cpython
	rm -rf $(CPYTHON_SITE)
	$(PYTHON) -m zipfile -e $(CPYTHON_OUT)/dist/stuntgres-*.whl $(CPYTHON_SITE)
	$(CPYTHON_RUN) --mode unit
	$(CPYTHON_RUN) --mode native
	$(PYTHON) -I -W error $(CPYTHON_SRC)/tools/wheel_smoke.py $(CPYTHON_SITE)
	$(if $(filter 1,$(REFERENCE)),$(CPYTHON_RUN) --mode oracle)
	$(if $(filter 1,$(SERVER)),$(CPYTHON_RUN) --mode server)

# jdbc: the JDBC driver over libspq (docs/JDBC.md). These targets need a JDK 17 or
# newer named by JAVA_HOME and Maven; they are not part of quickcheck.
JDBC_OUT = build/jdbc
JDBC_SRC = bindings/jdbc
JDBC_JARS = $(JDBC_OUT)/stuntgres-jdbc-*.jar

# Build the jar with the native files of this platform and check its layout.
jdbc: libspq
	$(MAKE) -C $(JDBC_SRC) jar LIBSPQ=$(CURDIR)/build/libspq/lib/libspq.so
	mkdir -p $(JDBC_OUT)
	cp $(JDBC_SRC)/target/stuntgres-jdbc-*.jar $(JDBC_OUT)/
	$(JDBC_SRC)/tools/check_jar.sh $(JDBC_JARS) $$(uname -m) --with-libspq

# Run the suite in unit and native mode and the jar smoke test; REFERENCE=1 adds
# reference and oracle mode (Docker), SERVER=1 adds server mode.
jdbc-check: jdbc
	$(MAKE) -C $(JDBC_SRC) check MODE=unit
	$(MAKE) -C $(JDBC_SRC) check MODE=native
	$(if $(filter 1,$(REFERENCE)),$(MAKE) -C $(JDBC_SRC) check MODE=reference)
	$(if $(filter 1,$(REFERENCE)),$(MAKE) -C $(JDBC_SRC) check MODE=oracle)
	$(if $(filter 1,$(SERVER)),$(MAKE) -C $(JDBC_SRC) check MODE=server)
	$(JAVA_HOME)/bin/java --enable-native-access=ALL-UNNAMED -cp $(JDBC_JARS) \
		$(JDBC_SRC)/tools/JarSmoke.java

# Install the jar into the local Maven repository (~/.m2, or the directory MAVEN_REPO
# names), so that Maven projects can depend on org.stuntgres:stuntgres-jdbc. A plain
# `mvn install` in bindings/jdbc would install a jar without the native libraries.
MAVEN_REPO ?=
MVN = mvn -B -q $(if $(MAVEN_REPO),-Dmaven.repo.local=$(abspath $(MAVEN_REPO)))
jdbc-install: jdbc
	$(MVN) org.apache.maven.plugins:maven-install-plugin:3.1.4:install-file \
		-Dfile=$$(ls $(JDBC_JARS)) -DpomFile=$(JDBC_SRC)/pom.xml

# samples: example projects that use stuntgres in their tests (samples/README.md). They
# download third-party dependencies and are not part of quickcheck.
SAMPLES_VENV = .cswd/venv/samples-python

samples-check: sample-simple sample-gorm sample-python sample-spring sample-spring-jpa

sample-simple sample-gorm: sample-%:
	cd samples/$* && go vet ./... && go test -count=1 ./...

sample-python: cpython
	$(PYTHON) -m venv $(SAMPLES_VENV)
	$(SAMPLES_VENV)/bin/pip install -q --disable-pip-version-check -r samples/python/requirements-dev.txt
	$(SAMPLES_VENV)/bin/pip install -q --disable-pip-version-check --force-reinstall --no-index $(CPYTHON_OUT)/dist/stuntgres-*.whl
	cd samples/python && env -u STUNTGRES_LIBSPQ -u _STUNTGRES_TEST_LIBPQ $(CURDIR)/$(SAMPLES_VENV)/bin/python -m pytest

sample-spring sample-spring-jpa: sample-%: jdbc-install
	cd samples/$* && $(MVN) test

# Run the production entry point of every sample against PostgreSQL 18.6 in Docker.
samples-postgres-check: sample-python jdbc-install
	SAMPLES_VENV=$(SAMPLES_VENV) MVN="$(MVN)" scripts/samples_postgres_check
