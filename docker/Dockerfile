FROM golang:1.26.0-bookworm@sha256:2a0ba12e116687098780d3ce700f9ce3cb340783779646aafbabed748fa6677c AS build
WORKDIR /src
COPY go.mod go.sum ./
COPY *.go ./
COPY cmd/stuntgres ./cmd/stuntgres
COPY dual ./dual
COPY internal ./internal
COPY pgserver ./pgserver
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOTOOLCHAIN=local go build -mod=readonly -trimpath -o /stuntgres ./cmd/stuntgres

FROM postgres:18.6-bookworm@sha256:afc7e2d441324c0388fa80c3d24f733b4194a4eb7f47dd8ee2b08eb1a24a647c
RUN rm -f /usr/lib/postgresql/18/bin/postgres /usr/lib/postgresql/18/bin/initdb \
    /usr/lib/postgresql/18/bin/pg_ctl /usr/lib/postgresql/18/bin/postmaster \
    /usr/local/bin/docker-ensure-initdb.sh /usr/local/bin/docker-enforce-initdb.sh
COPY --from=build /stuntgres /usr/local/bin/stuntgres
COPY --chmod=755 docker/postgres docker/docker-entrypoint.sh /usr/local/bin/
COPY docker/LICENSE.postgres-entrypoint /usr/local/share/licenses/stuntgres/postgres-entrypoint
ENTRYPOINT ["docker-entrypoint.sh"]
CMD ["postgres"]
