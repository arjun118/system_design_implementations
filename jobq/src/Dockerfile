FROM golang:1.26.1 AS builder


WORKDIR /app


COPY go.mod go.sum ./
COPY sdk/go/go.mod sdk/go/go.sum ./sdk/go/

RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

RUN CGO_ENABLED=0 GOOS=linux go build -o /app/api ./cmd/jobq-server

# run stage
FROM alpine:latest

WORKDIR /app

COPY --from=builder /app/api .
# default if not specified in docker compose
CMD ["./api"]
