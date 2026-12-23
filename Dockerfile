FROM golang:1.26-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /uigraph-cli .

FROM alpine:3.24
RUN apk add --no-cache ca-certificates git
# This runs as root on a repository mounted from the host, which another user owns, and git
# refuses to read such a repository. Any path, because the mount point is the caller's choice.
RUN git config --system --add safe.directory '*'
COPY --from=builder /uigraph-cli /usr/local/bin/uigraph-cli
ENTRYPOINT ["/usr/local/bin/uigraph-cli"]
