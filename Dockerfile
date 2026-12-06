# Stage 1: Build the React/TypeScript frontend
FROM node:22-alpine AS web-builder
WORKDIR /src/web

COPY web/package.json web/package-lock.json ./
RUN npm ci

COPY web/ ./
RUN npm run build

# Stage 2: Build the Go binary with embedded frontend
FROM golang:1.26-alpine AS go-builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/ollin ./cmd/ollin

# Stage 3: Minimal runtime image
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
  && addgroup -S ollin \
  && adduser -S -G ollin -H -s /sbin/nologin ollin

COPY --from=go-builder /out/ollin /usr/local/bin/ollin

USER ollin
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/ollin"]
