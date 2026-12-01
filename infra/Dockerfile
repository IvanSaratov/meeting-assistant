FROM golang:1.26-bookworm AS source
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .

FROM source AS unit
CMD ["go", "test", "-count=1", "-race", "./..."]

FROM source AS build
RUN CGO_ENABLED=0 go build -trimpath -o /tmp/httpapi ./cmd/httpapi

FROM alpine:3.23 AS httpapi
COPY --from=build /tmp/httpapi /usr/local/bin/httpapi
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/httpapi"]
