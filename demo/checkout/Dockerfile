# Demo shop checkout service (Go). Build context: demo/checkout.
FROM golang:1.27.5-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/checkout .

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/checkout /checkout
USER nonroot:nonroot
EXPOSE 9002
ENTRYPOINT ["/checkout"]
