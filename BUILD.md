# Building and testing the published source

Use this guide if you want to build your own Camera Analytics images.
Run the commands from the extracted release folder. The source includes
the protocol code used by the build.

## Build and install your own images

Choose how to deliver your images:

- **Build during setup.** For a [dedicated Ubuntu host](scripts/CUSTOMER_INSTALL.md#install-on-a-dedicated-ubuntu-host)
  or [managed VM](scripts/CUSTOMER_INSTALL.md#use-a-virtual-machine), prepare
  the build tools below and choose **build** during setup.
- **Build a local bundle.** Build on the deployment machine or another
  machine, then use the [bundle instructions](#build-a-local-bundle) for a
  dedicated host or managed VM.

### Build tools and target platform

1. **Set up the build machine.** Use Python 3.11+ and a running Docker engine
   with Buildx. You can build on a different machine from the one that runs
   Kubernetes. If setup runs the build, run it as the user with access to
   Docker and the builder.

   - **macOS.** Install and start [Docker Desktop](https://docs.docker.com/desktop/setup/install/mac-install/),
     which includes Buildx. With Homebrew, you can install and launch
     it with these commands, then finish the first-run setup in the app.

     ```sh
     brew install --cask docker-desktop
     open -a Docker
     ```

   - **Linux.** Follow the [Docker Engine guide for your distribution](https://docs.docker.com/engine/install/)
     and include the Buildx plugin. On Ubuntu, the official setup installs it
     as `docker-buildx-plugin` after adding Docker's apt repository.
   - If you need Python, use your OS package manager or the
     [Python installer](https://www.python.org/downloads/).

2. **Check the target architecture.** Dedicated Ubuntu hosts require
   `linux/amd64`. For a managed VM, choose `linux/amd64` (the default) or
   [build and install in an ARM64 VM](scripts/CUSTOMER_INSTALL.md#build-and-install-in-an-arm64-vm).
   Check the [release notes](RELEASE_NOTES.md) for platform qualification.

   On the build machine, check that the target appears under `Platforms`.

   ```sh
   python3 --version
   docker version
   docker buildx version
   docker buildx inspect --bootstrap
   ```

   If the target is missing, use a builder with a native worker for that
   architecture or follow [Docker's cross-platform build setup](https://docs.docker.com/build/building/multi-platform/).

### Build a local bundle

From the extracted release, run the build with your target platform. The
script builds all six application images and writes `customer-images.tar`.

```sh
python3 scripts/customer_build.py --platform linux/amd64
```

Continue with [local bundle setup](scripts/CUSTOMER_INSTALL.md#install-from-a-local-image-bundle).
This path uses a single K3s node. It still pulls database images from upstream
registries.

### Build options and troubleshooting

Run `python3 scripts/customer_build.py --help` for the argument list.

| Argument | Default |
| --- | --- |
| `--platform` | `linux/amd64` |
| `--output` | `customer-images.tar` |
| `--builder` | The selected Docker Buildx builder. |
| `--postgres-image`, `--influxdb-image` | The database images in the release inventory. |

If the selected builder cannot export OCI archives, create a Buildx container
builder and select it for the build.

```sh
docker buildx create --name camera-analytics --driver docker-container --bootstrap
python3 scripts/customer_build.py --builder camera-analytics --platform linux/amd64
```

The builder checks that both database images have a variant for the requested
platform. If it reports a missing variant, pass `--postgres-image IMAGE` or
`--influxdb-image IMAGE` for the relevant database. Use compatible PostgreSQL 15
with TimescaleDB and InfluxDB 2.7 images. To view a candidate's advertised
platforms, use `docker buildx imagetools inspect IMAGE`. The script resolves
the database references to digests before building application images.

The script saves the archive after all six builds succeed. It refuses to
overwrite an existing archive. Use `--output PATH` to keep multiple builds.

Base-image tags and package resolution may change over time. A source build
can produce different digests from those recorded in the release inventory.

## Modifying the source

### Source tests

Install Go 1.27, Python 3.11+ and Node.js 22+ for source development. Internet
access to public module/package registries is required. In the extracted package,
create a local Go workspace so Part 1 and the video service build with the
bundled protocols.

```sh
go work init ./part1 ./video-service ./proto/ingestion ./proto/part1-part3 ./proto/part1-video_service ./proto/part3-video_service
(cd part1 && go test ./...)
(cd video-service && go test ./...)
(cd part2 && GOWORK=off go test ./...)
(cd proto/ingestion && GOWORK=off go test ./...)
(cd proto/part1-part3 && GOWORK=off go test ./...)
(cd proto/part1-video_service && GOWORK=off go test ./...)
(cd proto/part3-video_service && GOWORK=off go test ./...)
python3 -m unittest discover -s scripts/tests -p 'test_customer*.py'
node --test part3/frontend/tests/*.test.*
python3 demo/generate.py --check
```

Use separate Python environments so each service's imports resolve independently:

```sh
python3 -m venv .venv-ingestion
.venv-ingestion/bin/python -m pip install -r ingestion/requirements-dev.txt
(cd ingestion && ../.venv-ingestion/bin/python -m pytest tests)
python3 -m venv .venv-backend
.venv-backend/bin/python -m pip install -r part3/backend/requirements-dev.txt
(cd part3/backend && DATABASE_URL=postgresql://test:test@localhost/test ../../.venv-backend/bin/python -m pytest tests)
```

The backend unit tests need a syntactically valid dummy `DATABASE_URL` at import
time; they replace database access with fakes. Part 2 database integration tests
skip when `DATABASE_URL` is unset. Run those separately with a disposable
PostgreSQL instance to exercise SQL and migrations.

These tests do not replace installation, browser, live-camera or persistence
acceptance. Any test requiring an external database needs an isolated test
instance; never supply production credentials.

### Protocol generation

Generated Go and Python files are included and are sufficient for builds.
Regeneration is only needed when editing schemas. Install `protoc` 7.36.1 and the Go
plugins below; record tool versions when changing generated files. The commands
use fixed plugin versions matching the current generated ingestion toolchain:

```sh
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.2
```

Put Go's binary directory on PATH, activate the ingestion environment, then run:

```sh
.venv-ingestion/bin/python -m grpc_tools.protoc -I proto --python_out=ingestion --grpc_python_out=ingestion proto/ingestion/ingestion.proto
.venv-ingestion/bin/python -m grpc_tools.protoc -I proto --python_out=part3/backend --grpc_python_out=part3/backend proto/part1-part3/part1_part3.proto
protoc -I proto --go_out=proto --go_opt=paths=source_relative --go-grpc_out=proto --go-grpc_opt=paths=source_relative proto/ingestion/ingestion.proto proto/part1-part3/part1_part3.proto proto/part1-video_service/part1_video.proto proto/part3-video_service/part3_video.proto
```

Review generated changes and rerun the affected service and protocol tests.
