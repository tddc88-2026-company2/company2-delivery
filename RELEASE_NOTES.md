# Customer release notes

The exact version, originating source commit, delivered image digests and file
checksums are recorded in `release-inventory.json`. Review this document for
each published version.

Independent customer acceptance remains pending; see the verification record.

## Included

- Kubernetes deployment using six application images and two persistent databases.
- HTTPS ingress with configurable frontend login.
- Synthetic metadata replay and optional live metadata and RTSP video from one
  or more cameras, configured during setup, for anomaly clips.
- Host and VM setup check the new installation with the synthetic replay,
  compare its anomalies with `demo/expectations.json` and then remove the
  demo data; `--skip-demo` skips the check.
- Verified HTTPS camera connections and snapshots by default. Setup can create
  a certificate for each camera from an installation CA.
- Source, migrations, protocol definitions and build/test instructions.

## Limits

- Platforms: published images are Linux amd64. A managed VM can also run
  Linux arm64 images built from this source. Measured CPU, memory, disk and
  retention limits remain to be established.
- Setup installs K3s on a dedicated Ubuntu 24.04 amd64 host or in a managed
  Ubuntu VM on a Linux or macOS workstation. Installing into an existing
  Kubernetes cluster is not supported.
- A dedicated host needs a DNS name and a matching certificate for the
  dashboard's HTTPS endpoint.
- Customer deployments default to 24 hours of video retention. The installer
  provides a 20-minute profile for staging and test environments. The rolling
  buffer is cleared when the video-service pod is replaced.
- Created camera certificates and multi-camera setup have been verified with
  one lab camera configured under several names on an arm64 managed VM. Several
  physical cameras have not yet been verified.
- Arbitrary-version upgrades, migration rollback and automated backup/restore have
  not been accepted. Preserve configuration and back up real data before upgrades.
- Some upstream build dependencies use version ranges or tags; delivered image
  digests identify the actual binaries, but source rebuilds are not bit-identical.

## Upgrading an existing configuration

Add the new release's exact `images.video-service` reference from
`release-inventory.json` when updating the other image references. Keep the
existing database credentials and persistent volumes. With a live camera
configured, ingestion now starts its RTSP stream for anomaly clips.

## Verification record

Offline installer/publisher tests and source checks are separate from runtime
acceptance. Ubuntu VM and single-node Kubernetes prerequisite preparation has
been exercised, including stop/checkpoint/restart. Record fresh results against
this exact release before changing the following pending status:

- Public anonymous download and image pulls: pending for this release.
- Isolated source builds and service tests: pending for this release.
- Dedicated-host and managed-VM installation from the release archive, synthetic
  replay and MP4 clip playback: pending.
- Browser/API results and persistence after restart: pending.
- Supported live camera and independently witnessed acceptance: pending.
- Automated application-image SBOMs, collected notices and review status:
  see `third-party/review.json`. A package scan does not establish complete
  license compliance.

Publication alone does not mark any of these checks complete. Record versions,
commands, outcomes and redacted evidence references here before final delivery.
