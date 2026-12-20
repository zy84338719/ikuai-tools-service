# Multi-stage production Dockerfile for ikuai-tools-service
# Build from parent directory containing both ikuai-tools-service, ikuai-agent, and ikuai-frontend:
#   docker build -f ikuai-tools-service/Dockerfile -t ikuai-tools-service:latest .

FROM --platform=$BUILDPLATFORM node:22-alpine AS frontend
WORKDIR /src/ikuai-frontend
COPY ikuai-frontend/package.json ikuai-frontend/package-lock.json ./
RUN npm ci --registry=https://registry.npmmirror.com
COPY ikuai-frontend/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS backend
ENV GOTOOLCHAIN=auto
ARG TARGETOS=linux
ARG TARGETARCH=arm64
WORKDIR /src
COPY ikuai-agent/go.mod ikuai-agent/go.sum ./ikuai-agent/
COPY ikuai-agent/ ./ikuai-agent/
COPY ikuai-tools-service/go.mod ikuai-tools-service/go.sum ./ikuai-tools-service/
WORKDIR /src/ikuai-tools-service
RUN go mod download
COPY ikuai-tools-service/ ./
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -ldflags="-s -w" -o /out/ikuai-tools-service ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=backend /out/ikuai-tools-service /usr/local/bin/ikuai-tools-service
COPY --from=frontend /src/ikuai-frontend/dist /app/web/dist
COPY ikuai-tools-service/configs/config.yaml.example /app/configs/config.yaml
VOLUME ["/app/data"]
EXPOSE 9997 9898 9100
ENTRYPOINT ["/usr/local/bin/ikuai-tools-service"]
CMD ["-config", "/app/configs/config.yaml"]
