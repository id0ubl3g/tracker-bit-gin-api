FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/trackerbit-api .

FROM alpine:3.22
RUN adduser -D -H -u 10001 trackerbit
COPY --from=build /out/trackerbit-api /usr/local/bin/trackerbit-api
USER trackerbit
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=5s --retries=5 \
  CMD wget -qO- "http://127.0.0.1:${APP_PORT:-8080}/api/health" >/dev/null || exit 1
ENTRYPOINT ["trackerbit-api"]
