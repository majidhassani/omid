FROM golang:1.23-alpine AS build

# proxy.golang.org is unreachable from some regions; override at build time if needed
ARG GOPROXY=https://goproxy.cn,https://goproxy.io,direct
ENV GOPROXY=${GOPROXY}

WORKDIR /src
RUN apk add --no-cache ca-certificates git

COPY go.mod go.sum* ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api

FROM alpine:3.21

WORKDIR /app
RUN apk add --no-cache ca-certificates tzdata

COPY --from=build /out/api /app/api
COPY docs /app/docs

EXPOSE 8080
ENTRYPOINT ["/app/api"]
