# One-off migration runner: goose plus both migration sets. Runs as a
# short-lived container before the services start (compose and release).
FROM golang:1.27.5-trixie AS build
WORKDIR /src
# goose v3.30.2 (latest) still requires golang.org/x/net v0.62.0, which is affected by
# CVE-2026-97044. Build it in a throwaway module with the patched x/net instead.
RUN go mod init goose-build \
 && go get github.com/pressly/goose/v3/cmd/goose@v3.30.2 \
 && go get golang.org/x/net@v0.64.0 \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /go/bin/goose github.com/pressly/goose/v3/cmd/goose

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /go/bin/goose /goose
COPY db/postgres/migrations /migrations/postgres
COPY db/clickhouse/migrations /migrations/clickhouse
USER nonroot:nonroot
ENTRYPOINT ["/goose"]
