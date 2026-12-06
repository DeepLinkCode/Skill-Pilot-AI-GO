# syntax=docker/dockerfile:1
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/skillpilot ./cmd/server

# Distroless static: no shell, package manager or libc; runs as UID 65532.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/skillpilot /skillpilot
ENV HTTP_ADDR=:8080
EXPOSE 8080
USER nonroot:nonroot
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=15s --timeout=5s --start-period=20s --retries=3 CMD ["/skillpilot", "healthcheck"]
ENTRYPOINT ["/skillpilot"]
