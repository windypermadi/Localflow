FROM golang:1.26-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/transfer-server ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app

COPY --from=builder /out/transfer-server /app/transfer-server
COPY web /app/web
RUN mkdir -p /app/storage/uploads

EXPOSE 8090
CMD ["/app/transfer-server"]

