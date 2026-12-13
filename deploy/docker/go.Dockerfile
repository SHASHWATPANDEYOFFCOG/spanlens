# Builds one Spanlens binary (ingest, processor or api) into a distroless,
# non-root image. Usage:
#   docker build -f deploy/docker/go.Dockerfile --build-arg BIN=api -t spanlens-api .
FROM golang:1.27.5-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG BIN
RUN test -n "$BIN" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/app ./cmd/$BIN

# distroless/static has no shell or package manager: nothing to exploit
# beyond the binary itself. The nonroot tag runs as UID 65532.
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/app /app
USER nonroot:nonroot
ENTRYPOINT ["/app"]
