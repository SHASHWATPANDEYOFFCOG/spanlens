# One-off migration runner: goose plus both migration sets. Runs as a
# short-lived container before the services start (compose and release).
FROM golang:1.27.5-trixie AS build
RUN CGO_ENABLED=0 go install -trimpath -ldflags="-s -w" github.com/pressly/goose/v3/cmd/goose@v3.30.2

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /go/bin/goose /goose
COPY db/postgres/migrations /migrations/postgres
COPY db/clickhouse/migrations /migrations/clickhouse
USER nonroot:nonroot
ENTRYPOINT ["/goose"]
