# Camera Analytics customer releases

This repository contains published source snapshots and Kubernetes deployment
instructions. Each version identifies its original application commit and exact
prebuilt image digests in `release-inventory.json`. Releases also include image
SBOMs, collected third-party notices and their review status under `third-party/`.

## Download and verify the release

1. Open this repository’s **Releases** page and select the release
   you want to install.
2. Open a terminal in an empty download folder. Before running this block,
   replace `vX.Y.Z` with the full tag shown on the release page, including any
   `-rc` suffix.

   ```sh
   TAG='vX.Y.Z'
   ARCHIVE="company2-delivery-${TAG}.tar.gz"
   ```

3. Download the archive and its checksum into that folder.

   If you have the GitHub CLI, run this command to download both files, then
   continue to step 4.

   ```sh
   gh release download "$TAG" --repo tddc88-2026-company2/company2-delivery \
     --pattern "$ARCHIVE" --pattern "$ARCHIVE.sha256"
   ```

   For a browser download, open **Assets** and save `company2-delivery-TAG.tar.gz`
   and `company2-delivery-TAG.tar.gz.sha256` to the download folder. If the
   browser saved a `.tar` file, download the original `.tar.gz` again with
   automatic extraction disabled so you can verify its checksum.

4. Verify and extract the archive using **one** of these blocks. Extraction only
   runs after the checksum passes. If it fails, download both assets again.

   Ubuntu/Linux:

   ```sh
   sha256sum -c "$ARCHIVE.sha256" &&
     tar -xzf "$ARCHIVE" &&
     cd "company2-delivery-${TAG}"
   ```

   macOS:

   ```sh
   shasum -a 256 -c "$ARCHIVE.sha256" &&
     tar -xzf "$ARCHIVE" &&
     cd "company2-delivery-${TAG}"
   ```

## Install

If you plan to use your own images, follow the [build guide](BUILD.md#build-and-install-your-own-images)
to prepare Docker and Buildx or create an image bundle
that matches the Linux architecture of your deployment.

Camera Analytics supports two installation paths. Follow the guide for the
environment where you want to run it.

- **Dedicated Ubuntu host.** Run Camera Analytics on an Ubuntu server where
  setup installs K3s. Clients reach the dashboard over HTTPS on your network.
  [Dedicated Ubuntu host setup](scripts/CUSTOMER_INSTALL.md#install-on-a-dedicated-ubuntu-host)
- **Local workstation with a managed VM.** Evaluate Camera Analytics on
  Linux or macOS in an Ubuntu VM that setup creates for you.
  [Managed VM setup](scripts/CUSTOMER_INSTALL.md#use-a-virtual-machine)

For a private release, have a
[registry pull credential](scripts/CUSTOMER_INSTALL.md#registry-access) ready.

See the [release notes](RELEASE_NOTES.md) for supported configurations and the
[third-party notices](THIRD_PARTY_NOTICES.md) for redistribution information.
The project-owned application code is licensed under [MIT](LICENSE).
