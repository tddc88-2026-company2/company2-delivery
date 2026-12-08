# Third-party components and notices

`LICENSE` contains the MIT License for the project-owned application code,
copyright Company 2 contributors.
Third-party modules, generated-code runtimes, base images and database images
retain their own licenses. The project license does not relicense those components.

## Inventory sources

| Component | Dependency declarations |
|---|---|
| Part 1 and Part 2 | Their `go.mod` and `go.sum` files |
| Protocol modules | Each `proto/*/go.mod` and `go.sum` |
| Ingestion | `ingestion/requirements.txt`, with exact versions in `ingestion/requirements.lock` |
| Dashboard API | `part3/backend/requirements.txt`, with exact versions in `part3/backend/requirements.lock` |
| Container operating systems and runtime packages | All application Dockerfiles and actual image contents |
| PostgreSQL/TimescaleDB and InfluxDB | Digest-pinned upstream images in `release-inventory.json` |

## Release inventory and notice evidence

Each published release includes:

- [Image SBOMs](third-party/sbom.json), tied to the originating source commit.
- [Collected original notice texts](third-party/notices.tar.gz), indexed by hash
  and original image/module path. The archive preserves original bytes.
- [Review status](third-party/review.json), tied to the exact six application
  image digests and the SBOM/notice checksums.

Download `corresponding-source.tar.gz` and `corresponding-source.tar.gz.sha256`
from the Assets section of the same GitHub release as the customer archive.
Run `sha256sum -c corresponding-source.tar.gz.sha256` in the download directory.
The bundle's `index.json` maps each audited application image digest, package
and version to its source files.

Private rehearsals may contain pending review items. Public publication requires
recorded component and scope reviews. Automation collects evidence and flags
new, changed or unresolved components. Human reviewers decide legal compatibility. The notice archive may include
copyright manifests referring to additional material; retain the required texts
and complete applicable source arrangements before redistribution.

Review base images, generated-code runtimes, vendor/native code and both upstream
database distributions alongside direct application dependencies. Include FFmpeg
and its bundled dependencies in the ingestion, part3 and video-service image reviews.
A scanner can miss components, so its inventory is not a completeness guarantee.

## Database distributions

The installer pulls the pinned database images directly from their upstream
registries; the publisher copies only the six application images. These
upstream distributions are not covered by the project's MIT license.

- TimescaleDB contains Apache-licensed and Timescale-licensed components. Review
  the [upstream license](https://github.com/timescale/timescaledb/blob/2.28.3/LICENSE)
  and [Timescale terms](https://github.com/timescale/timescaledb/blob/2.28.3/tsl/LICENSE-TIMESCALE)
  for the version selected by the release inventory. Do not describe the complete
  TimescaleDB distribution as MIT or Apache-only.
- PostgreSQL and pgvector have their own notices. The database image can contain
  additional extensions and utilities; its image digest is the audit boundary.
- InfluxDB 2.7.12's application license is
  [MIT](https://github.com/influxdata/influxdb/blob/v2.7.12/LICENSE).
  Its container also includes separately licensed operating-system packages,
  command-line tools and transitive dependencies.

The ingestion, part3 and video-service images include GPL-licensed FFmpeg builds.
The GPL applies to each of those images as a whole. Anyone who redistributes
them must pass on the matching corresponding-source bundle and notices.
Each release ties its evidence to the exact image digests.
