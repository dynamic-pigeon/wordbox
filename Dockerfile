# ---- 前端：npm ci → vite build，产物输出到 /src/internal/web/dist ----
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# ---- 后端：静态编译（modernc sqlite 纯 Go，无 CGO） ----
FROM golang:1.26-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/web/dist ./internal/web/dist
RUN go build -trimpath -ldflags="-s -w" -o /wordbox ./cmd/wordbox

# ---- 运行：alpine + 非 root 用户；数据在 /data ----
FROM alpine:3.21
RUN apk add --no-cache ca-certificates && adduser -D -H -u 10001 wordbox
COPY --from=build /wordbox /usr/local/bin/wordbox
ENV WORDBOX_DATA=/data WORDBOX_HOST=0.0.0.0 WORDBOX_PORT=7610 WORDBOX_NO_OPEN=1
VOLUME /data
EXPOSE 7610
USER wordbox
ENTRYPOINT ["wordbox"]
CMD ["serve"]
