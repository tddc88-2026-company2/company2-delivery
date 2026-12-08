FROM golang:1.27-alpine AS builder

WORKDIR /app

COPY go.mod go.sum* ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /bin/part2 ./cmd/server

# Pinned by digest so that a rebuild starts from the Debian packages whose
# license notices are reviewed. To update, take the new index digest
# from `docker buildx imagetools inspect gcr.io/distroless/static-debian12`,
# change it in part1/Dockerfile and part2/Dockerfile together, and rerun the
# delivery audit.
FROM gcr.io/distroless/static-debian12@sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2

COPY --from=builder /bin/part2 /part2

EXPOSE 8001

ENTRYPOINT ["/part2"]
