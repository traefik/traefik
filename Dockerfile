# syntax=docker/dockerfile:1
FROM alpine:3.25

RUN apk add --no-cache --no-progress ca-certificates tzdata

ARG TARGETPLATFORM
COPY ./dist/$TARGETPLATFORM/traefik /
COPY third_party/NOTICE.md third_party/THIRD_PARTY_LICENSES.html /third_party/

EXPOSE 80
VOLUME ["/tmp"]

ENTRYPOINT ["/traefik"]
