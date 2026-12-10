FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /tmp/httpapi ./cmd/httpapi

FROM alpine:3.23 AS httpapi
COPY --from=build /tmp/httpapi /usr/local/bin/httpapi
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/httpapi"]
