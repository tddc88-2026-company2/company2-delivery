# Pinned to Go 1.27.4, the reviewed stdlib version. A floating tag lets a
# rebuild pick up a new Go release, which blocks the license gate. Change
# it only together with the license review.
FROM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS builder

WORKDIR /app
RUN apk add --no-cache git

ENV GOPRIVATE=gitlab.liu.se/*
ARG CI_JOB_TOKEN
ARG PROTO_SOURCE=remote

COPY video-service/go.mod video-service/go.sum ./video-service/
COPY proto/part3-video_service/ ./proto/part3-video_service/
COPY proto/part1-video_service/ ./proto/part1-video_service/

WORKDIR /app/video-service
# Keep authentication and cleanup in the same layer.
RUN set -eu; \
    case "$PROTO_SOURCE" in \
      remote) \
        (umask 077; printf 'machine gitlab.liu.se login gitlab-ci-token password %s\n' "${CI_JOB_TOKEN:?Set CI_JOB_TOKEN or GITLAB_TOKEN for private proto downloads}" > /root/.netrc) ;; \
      bundled) \
        for module in part1-video_service part3-video_service; do \
          go mod edit -replace="gitlab.liu.se/tddc88-2026/company2/proto/$module=../proto/$module"; \
        done ;; \
      *) echo 'PROTO_SOURCE must be remote or bundled' >&2; exit 1 ;; \
    esac; \
    go mod download all; \
    rm -f /root/.netrc

COPY video-service/cmd/ ./cmd/
COPY video-service/internal/ ./internal/
RUN CGO_ENABLED=0 GOOS=linux go build -mod=readonly -o /bin/video-service ./cmd/server

# ---- Final image with FFmpeg ----
# Pinned by digest so that a rebuild starts from the Alpine packages whose
# license notices are reviewed. The packages added below still come
# from the Alpine 3.24 repository at build time. To update, take the new index
# digest from `docker buildx imagetools inspect alpine:3.24` and rerun the
# delivery audit.
FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

RUN apk add --no-cache ffmpeg ca-certificates tzdata

WORKDIR /app
COPY --from=builder /bin/video-service /usr/local/bin/video-service

# Recordings are for video-service only; a new volume copies this mode.
RUN mkdir -p -m 0750 /data/raw_video

ENV GRPC_PORT=50053 \
    RAW_VIDEO_DIR=/data/raw_video \
    RAW_RETENTION_MINUTES=1440 \
    FFMPEG_PATH=ffmpeg

EXPOSE 50053

VOLUME ["/data/raw_video"]

ENTRYPOINT ["/usr/local/bin/video-service"]
