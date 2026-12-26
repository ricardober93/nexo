FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/nexo-api ./cmd/api \
 && CGO_ENABLED=0 go build -o /out/nexo-worker ./cmd/worker \
 && CGO_ENABLED=0 go build -o /out/nexo ./cmd/nexo \
 && CGO_ENABLED=0 go build -o /out/nexo-provider-simulator ./cmd/provider-simulator

FROM alpine:3.20
RUN apk add --no-cache ca-certificates \
 && mkdir -p /var/log/nexo \
 && chown -R nobody:nobody /var/log/nexo
WORKDIR /app
COPY --from=build /out/ /app/
USER nobody
