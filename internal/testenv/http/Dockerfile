FROM golang:1.27.5-alpine AS build
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY tracer/ tracer/
COPY internal/testenv/http/*.go internal/testenv/http/

RUN CGO_ENABLED=0 go build -o /http-service ./internal/testenv/http

FROM alpine:3.23

COPY --from=build /http-service /usr/local/bin/http-service

USER nobody
ENTRYPOINT ["http-service"]
