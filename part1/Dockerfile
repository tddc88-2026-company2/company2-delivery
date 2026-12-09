# Pinned to Go 1.27.4, the reviewed stdlib version. A floating tag lets a
# rebuild pick up a new Go release, which blocks the license gate. Change
# it only together with the license review.
FROM golang:1.27.4-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS builder

WORKDIR /app
RUN apk add --no-cache git

ENV GOPRIVATE=gitlab.liu.se/*
ARG CI_JOB_TOKEN
ARG PROTO_SOURCE=remote

COPY part1/ ./part1/
COPY proto/ingestion/ ./proto/ingestion/
COPY proto/part1-part3/ ./proto/part1-part3/
COPY proto/part1-video_service/ ./proto/part1-video_service/

WORKDIR /app/part1
# Keep authentication and cleanup in the same layer.
RUN set -eu; \
    case "$PROTO_SOURCE" in \
      remote) \
        umask 077; \
        printf 'machine gitlab.liu.se login gitlab-ci-token password %s\n' "${CI_JOB_TOKEN:?Set CI_JOB_TOKEN or GITLAB_TOKEN for private proto downloads}" > /root/.netrc ;; \
      bundled) \
        for module in ingestion part1-part3 part1-video_service; do \
          go mod edit -replace="gitlab.liu.se/tddc88-2026/company2/proto/$module=../proto/$module"; \
        done ;; \
      *) echo 'PROTO_SOURCE must be remote or bundled' >&2; exit 1 ;; \
    esac; \
    go mod download; \
    CGO_ENABLED=0 GOOS=linux go build -o /bin/part1 ./cmd/server; \
    rm -f /root/.netrc

# ---- Final image ----
# Pinned by digest so that a rebuild starts from the Debian packages whose
# license notices are reviewed. To update, take the new index digest
# from `docker buildx imagetools inspect gcr.io/distroless/static-debian12`,
# change it in part1/Dockerfile and part2/Dockerfile together, and rerun the
# delivery audit.
FROM gcr.io/distroless/static-debian12@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2

COPY --from=builder /bin/part1 /part1

EXPOSE 50051

ENTRYPOINT ["/part1"]
