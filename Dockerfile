FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web ./web
COPY config.yaml.example ./
RUN test -z "$(gofmt -l cmd internal web)" && go vet ./... && go test -race ./...
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/datenight ./cmd/datenight

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/datenight /usr/local/bin/datenight
# config.yaml, data/ and static/images/ are mounted here (see docker-compose.yaml).
WORKDIR /app
USER 1000:1000
EXPOSE 9150
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --start-interval=1s --retries=3 \
    CMD ["/usr/local/bin/datenight", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/datenight"]
