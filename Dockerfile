# certwarden ships one multi-role image. Select the role with CERTWARDEN_ROLE
# (server|agent) or override the container command.

ARG GO_VERSION=1.25
FROM golang:${GO_VERSION}-alpine AS build

WORKDIR /src
RUN apk add --no-cache ca-certificates git

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/warden-server ./cmd/warden-server && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath \
      -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/warden-agent ./cmd/warden-agent

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata tini su-exec && \
    addgroup -S -g 10001 certwarden && \
    adduser -S -D -H -u 10001 -G certwarden certwarden && \
    mkdir -p /var/lib/certwarden /etc/certwarden && \
    chown -R certwarden:certwarden /var/lib/certwarden /etc/certwarden

COPY --from=build /out/warden-server /out/warden-agent /usr/local/bin/
COPY deploy/docker/entrypoint.sh /usr/local/bin/certwarden-entrypoint
RUN chmod 0755 /usr/local/bin/warden-server /usr/local/bin/warden-agent /usr/local/bin/certwarden-entrypoint

ENV CERTWARDEN_ROLE=server \
    CERTWARDEN_DATA_DIR=/var/lib/certwarden \
    CERTWARDEN_MASTER_KEY_FILE=/run/secrets/master_key \
    CERTWARDEN_TRACE_DIR=/var/lib/certwarden/traces

USER 10001:10001
WORKDIR /var/lib/certwarden
VOLUME ["/var/lib/certwarden"]
EXPOSE 8443

ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/certwarden-entrypoint"]
CMD ["serve", "--config", "/etc/certwarden/server.yaml"]
