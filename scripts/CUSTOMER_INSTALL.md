# Customer Kubernetes installation

Run setup from the [verified, extracted release](../README.md#download-and-verify-the-release).
Install Python 3.11+ before running setup. Setup can install missing tools
for your chosen destination. To build images during setup, prepare a running
Docker engine with Buildx first.
Published images are the default. If setup asks for registry credentials, enter
your [read-only pull credential](#registry-access) before confirming.
For automated installs, see [noninteractive setup](#noninteractive-setup).
If a setup step fails, see [retry setup](#retry-setup).

## Install on a dedicated Ubuntu host

1. Use a fresh, dedicated Ubuntu 24.04 amd64 host with sudo, Internet access to
   K3s and the registries, and space for the [database and video storage](#defaults-and-requirements).
   Setup uses apt to install curl, CA certificates, and timezone data as needed.

2. Point your dashboard DNS name at the host and allow TCP 443 from clients.
   Have a matching PEM chain (leaf first) and key ready.

3. From the extracted release on the host, run setup as your regular user.

   ```sh
   python3 scripts/customer_install.py setup --target host
   ```

   1. Choose **published**, or choose **build** to build on the host or use a
      [local bundle](#install-from-a-local-image-bundle).
   2. Enter the dashboard hostname, certificate chain path, and private key path.
      If you selected **build**, choose whether to build now or supply a bundle.
   3. Review the settings and confirm **Proceed**. Setup installs missing
      packages, installs K3s, and deploys Camera Analytics. It may ask for sudo.
      Last, it checks the installation with the
      [camera-free demo](#camera-free-demo) and removes the demo data.

4. Open the printed HTTPS address from a client that trusts the certificate
   issuer.

## Use a virtual machine

1. Use a Linux or macOS workstation with Python 3.11+. On Ubuntu or Debian,
   setup uses apt and may ask for sudo when it installs missing VM tools.
   On macOS, setup uses Homebrew for QEMU, xorriso, and rsync if needed, and
   expects the system OpenSSH, curl, and OpenSSL commands. Install the tools
   manually on other Linux distributions. Allow Internet access to download
   packages, the Ubuntu cloud image, K3s, and container images. Allow 8 GiB
   RAM for the guest and space for its sparse 80 GiB disk.
2. From the extracted release on the workstation, run setup.

   ```sh
   python3 scripts/customer_install.py setup --target vm
   ```

   1. At the image source prompt, the value in square brackets is the default.
      On a fresh setup, press Enter to accept `[published]`, or type `build`
      and press Enter to switch. If you choose `build`, choose whether to
      build on your workstation with Docker and Buildx or supply a
      [local bundle](#install-from-a-local-image-bundle).
   2. Review the settings and confirm **Proceed**. Setup installs missing
      workstation tools, starts the Ubuntu VM, installs K3s, and deploys
      Camera Analytics. It also creates the dashboard's localhost certificate.
      In interactive macOS setup, answer **yes** to trust it for localhost in
      your login keychain. Approve the macOS prompt if it appears.
      Last, setup checks the installation with the
      [camera-free demo](#camera-free-demo) and removes the demo data.
      If setup stalls or fails, see [VM settings and recovery](#vm-settings-and-recovery).

3. Open the printed dashboard URL, `https://localhost:8443/` by default.
   If your browser still reports a trust error, follow the
   [VM certificate instructions](#trust-the-vm-certificate).

### Build and install in an ARM64 VM

On an Apple Silicon Mac with Docker and Buildx, run this from the extracted
release to build the application images and boot an ARM64 Ubuntu guest with
hardware acceleration:

```sh
python3 scripts/customer_install.py setup --target vm --images build --platform linux/arm64
```

Choose **build** when prompted. Setup saves the bundle as
`customer-images-arm64.tar` and reuses it on retry. A prepared ARM64 bundle
passed with `--image-bundle` also selects an ARM64 guest. Published images
use the default AMD64 guest.

If you already installed into an AMD64 VM, use a fresh `--vm-dir` and
`--config` for the ARM64 VM. To run both at once, also choose unused ports
with `--ssh-port` and `--https-port`.

### Trust the VM certificate

Use these steps on Linux, after noninteractive setup, or if macOS setup
skipped or could not configure trust. From the workstation, import the
printed `localhost.crt` file into your browser or OS certificate
store and trust it for website identification. With macOS Keychain Access,
import it into the login keychain and enable trust for SSL. With Firefox,
open **Settings → Privacy & Security → Certificates → View Certificates**
and add a server exception for the printed address after confirming the
certificate matches the file. Keep `localhost.key` private.

If the VM certificate expires, rerun setup with the same VM directory. Setup
replaces the certificate in place. Remove the old certificate from your
trust store or clear its browser exception, then trust the replacement
`localhost.crt` using the steps above.

## Dashboard and status

On a dedicated host, run this from the extracted release on the host:

```sh
sudo env KUBECONFIG=/etc/rancher/k3s/k3s.yaml python3 scripts/customer_install.py status
```

On a managed VM, open the guest shell as in the [demo below](#camera-free-demo)
and run the guest's replay command with `status` in place of `replay`.

This command reports workload readiness and prints the dashboard URL. On a
fresh database the dashboard may be empty. To check that data reaches it, run
the [camera-free demo](#camera-free-demo) or [connect a camera](#optional-live-camera).

Closing the browser leaves the application running.

## Camera-free demo

Setup on a dedicated host or a managed VM checks each installation with this
demo, after the deployment and the VM certificate step and before you
connect a camera. It replays the synthetic tracks, waits up to 3 minutes for
their anomalies and compares them with `demo/expectations.json`, as the
[anomaly check](#verify-replay-anomalies) below does. It prints
`Demo check: PASS`, or the path of `replay-check/mismatches.json` with the
differences (inside the guest for the VM). It then removes everything
the replay stored: its tracks, events, anomalies and InfluxDB points, the
temporary demo baselines, and `Demo zone` and the camera entry if the
replay added them. Data from other cameras and earlier recordings is kept.
The demo data is removed also when the replay or the check fails, and
Part 2 is back in normal mode. Setup then reports the failure; the
installation stays usable. If the removal itself fails, the next setup run
removes that demo's data first. To retry the check alone, add `--smoke-test`
to the replay command for your destination below. Setup skips the demo
once a live camera is configured. For automated installs, add `--skip-demo`
to setup to skip it.

During the replay, also a manual one, Part 2 treats the whole day as
operating hours, so the check gives the same results at any time of day.
Normal mode restores the default operating hours.

To replay the demo by hand and keep its data, start from the extracted release
folder and use the commands for your destination.

- Dedicated Ubuntu host, on that host:

  ```sh
  sudo env KUBECONFIG=/etc/rancher/k3s/k3s.yaml python3 scripts/customer_install.py replay
  ```

- Managed VM. Open the shell from your workstation, then run the remaining
  lines inside the guest:

  ```sh
  python3 scripts/customer_vm.py shell --vm-dir "$HOME/.cache/company2-vm/analytics"
  cd ~/analytics-release &&
    KUBECONFIG="$HOME/.kube/config" python3 scripts/customer_install.py replay
  ```

Replay requires the ingestion image from the same release and a deployment
without live ingestion. It adds synthetic records under your configured
`camera_id` and keeps existing data. Wait for it to finish before running
other deployment commands. If replay is killed or reports a cleanup failure,
restore cluster access and rerun `deploy` before using live ingestion.

Refresh the dashboard and look for the dwell anomalies in **Demo zone** for
the 36-second Human and 301-second Car tracks. A successful replay prints the
path to a new `replay-report-*.json` file. Use that report to verify this run's
results if the dashboard also shows earlier data. The demo uses synthetic
baselines. In live mode, anomaly evaluation needs matching historical data.
See the [demo fixture guide](../demo/README.md) for all expected results.

### Verify replay anomalies

After replay completes, use the machine that has the report. Set `DASHBOARD`
to the printed URL without a trailing slash and `REPORT` to the exact report
filename. For a private CA, add `--cacert PATH` to curl. For Basic Auth, add
`--user YOUR_USERNAME` and enter the password when prompted.

```sh
DASHBOARD='https://dashboard.example.org'
REPORT='replay-report-EXAMPLE.json'
curl -fsS "$DASHBOARD/api/anomalies?limit=500" -o replay-anomalies.json &&
  python3 scripts/validate_demo.py --report "$REPORT" \
    --anomalies-json replay-anomalies.json --output replay-check
```

For the managed VM, use this block from `~/analytics-release` **inside the
guest**. Set `REPORT` to the printed filename. Set `HTTPS_PORT` to the port
selected during setup if you changed the default.

```sh
REPORT='replay-report-EXAMPLE.json'
HTTPS_PORT=8443
curl -fsS --cacert ../analytics-inputs/localhost.crt \
  -H "Host: localhost:$HTTPS_PORT" \
  'https://localhost/api/anomalies?limit=500' -o replay-anomalies.json &&
  python3 scripts/validate_demo.py --report "$REPORT" \
    --anomalies-json replay-anomalies.json --output replay-check
```

The script checks the fixture checksum, selects anomalies by that
report's track IDs, and compares them with `demo/expectations.json`. It prints
`PASS` on a match and writes any missing, unexpected, duplicate, or changed
anomalies to `replay-check/mismatches.json`. If the response contains 500 rows,
narrow the API query to the replay's camera and time range before comparing.
This check covers dashboard anomalies for the replay's tracks. The fixture
lists additional expectations for events, features, and baselines.

## Configuration and deployment details

### Registry access

For private images, obtain a read-only credential for the application registry
shown in `release-inventory.json`. Interactive setup prompts for the registry
username and token when the release images are private. Input for the token is
hidden. For automation, provide `--registry-auth PATH` pointing to private Docker authentication JSON with an inline `auth` entry for
each application registry. The entry's value is Base64 for `username:token`
under `{"auths":{"REGISTRY":{"auth":"ENCODED_VALUE"}}}`. Keep the file private
and use a dedicated pull-only credential. Setup scopes the entries to the
application registries and installs a pull Secret in the
customer namespace after Kubernetes is ready.

### Install from a local image bundle

Use the [bundle created by the build guide](../BUILD.md#build-and-install-your-own-images).
At the setup step for your [dedicated host](#install-on-a-dedicated-ubuntu-host)
or [managed VM](#use-a-virtual-machine), add
`--images build --image-bundle customer-images.tar` using the bundle's path.
For a dedicated host, copy the bundle to the host if you built it elsewhere.
For a managed VM, run setup **on the workstation**. It transfers the bundle and
imports it in the guest. Kubernetes still pulls database images from upstream.

### Noninteractive setup

Add `--non-interactive` and supply the destination-specific answers.
Dedicated-host setup requires your `--host`, `--certificate-file` and
`--key-file`. Managed VM setup needs no endpoint options. Use the options above
for private images and local bundles. Noninteractive apt installs and local K3s
operations require sudo authorization before you invoke setup.
Run `python3 scripts/customer_install.py --help` for options.

### Defaults and requirements

Setup keeps private state alongside `customer-config.json`. Back up the config
and certificate files, and run one installer operation at a time from the
extracted release root.

The default namespace is `analytics-system`. The installer creates it or
requires its ownership label if it already exists. The default configuration
requests two 5 Gi persistent volumes from the default StorageClass and uses
the [24-hour video profile](#video-retention). Setup installs the release’s
pinned K3s version on the dedicated host or in the managed VM. The host or VM
needs DNS and HTTPS access to the registries listed in `release-inventory.json`.
The numbered flows assume a DNS hostname for the dedicated host.

### Customize a fresh installation

For custom namespace, storage, or camera settings on a dedicated host, create a
config from the extracted release:

```sh
python3 scripts/customer_install.py init
```

Edit `customer-config.json`, keeping the generated credentials and the release
tag, commit, and image references from the bundled inventory. [Save the HTTPS
settings](#save-and-apply-https-settings), run
`python3 scripts/customer_install.py verify-release`, then apply the config with
the [deploy command below](#save-and-apply-https-settings).

### Renew the dashboard certificate

Start with your saved `customer-config.json` from the dedicated Ubuntu host
installation. Back it up, [save the replacement certificate and
key](#save-and-apply-https-settings), then apply the config. For a managed VM,
see [Trust the VM certificate](#trust-the-vm-certificate).

#### Save and apply HTTPS settings

Use your dashboard hostname and the paths to the PEM certificate chain and
private key. If the config is stored elsewhere, pass `--config PATH` to each
command.

```sh
python3 scripts/customer_install.py configure-endpoint \
  --host dashboard.example.org \
  --certificate-file /path/to/dashboard.crt \
  --key-file /path/to/dashboard.key
```

Apply the config on the dedicated host.

```sh
sudo python3 scripts/customer_install.py deploy --bootstrap
```

After renewal, open the dashboard and check that it serves the replacement
certificate.

### Retry setup

Correct the reported problem and rerun setup from the same extracted folder
with the same options. Keep the saved configuration, TLS files, bundle, and VM
directory. Setup resumes using the saved settings and Kubernetes identity.
After renewing a host certificate with `configure-endpoint`, omit the old
certificate and key flags when retrying to use the saved paths.
For Kubernetes API timeouts, check cluster access before retrying. On the
dedicated host, run:

```sh
sudo k3s kubectl --request-timeout=30s get --raw='/readyz'
```

See [VM settings and recovery](#vm-settings-and-recovery) for guest diagnostics.

Rollouts and jobs wait up to 600 seconds by default (`--timeout SECONDS`).
Kubernetes API requests wait up to 120 seconds (`--request-timeout SECONDS`).
If deployment fails, check the reported workload and PVC status and use the
suggested pod log command. Redact credentials before sharing logs. If a staged
setup or certificate renewal fails, retry the same `deploy` command after
correcting the cause.

Back up the configuration, TLS files, and databases before upgrading, and
check migration compatibility. Run deployment from a machine that can reach
the dashboard. For a private CA, trust the CA locally or set `SSL_CERT_FILE`
to its PEM bundle. For Basic Auth, set `CUSTOMER_DASHBOARD_BASIC_AUTH` to
`username:password` in the operator environment.

If Part 2 is unready, forward its port and read the last processing error.
Run this on the dedicated host, or in the guest shell of a managed VM with
`kubectl` in place of `sudo k3s kubectl`. Use your configured namespace if it
differs from `analytics-system`.

```sh
sudo k3s kubectl -n analytics-system port-forward deployment/part2 8001:8001
```

In another terminal on the same machine:

```sh
curl -sS http://localhost:8001/ready
```

### Video retention

Customer installs default to 24 hours of video retention. Add
`--video-retention 20m` to `setup` or `init` for a shorter video buffer. For an existing setup, edit `video_retention` in the config and run `deploy` again.

| Profile | Raw video limit | Clip cache limit | Ephemeral storage request / limit |
| --- | --- | --- | --- |
| `24h` (customer default) | 48 GiB per camera | 2 GiB | 50 / 51 GiB for one camera |
| `20m` | 2 GiB | 1 GiB | 3 / 4 GiB |

The 24-hour budget assumes approximately 4 Mbit/s per camera. Check that the
host or VM disk and any namespace quota can accommodate the selected profile.
The buffer and clip cache are cleared when the video-service pod is replaced.

### VM settings and recovery

Run these commands from the extracted release on your workstation. The default
VM directory is `~/.cache/company2-vm/analytics`. Use the same `--vm-dir` and
setup options as before if you customized them.

For manual installation of VM tools on Ubuntu or Debian, an ARM64 guest
needs `qemu-system-arm` and `qemu-efi-aarch64` in place of `qemu-system-x86`.

**While setup prints dots**, watch the guest console for package and K3s
progress from a second terminal. Press Ctrl-C to stop watching the log.

```sh
tail -f "$HOME/.cache/company2-vm/analytics/console.log"
```

**If cloud-init reports an error**, check the console for the failed step.
After correcting the cause, run repair on the same running VM. Setup resumes
only if repair succeeds. The old cloud-init error may still appear, followed by
the prerequisite recheck.

```sh
python3 scripts/customer_vm.py repair --vm-dir "$HOME/.cache/company2-vm/analytics" &&
  python3 scripts/customer_install.py setup --target vm
```

**If application rollout times out after `VM prerequisites ready`** and the
workloads are progressing slowly under emulation, retry with longer
deployment waits. For an image pull error, check [registry access](#registry-access)
before retrying.

```sh
python3 scripts/customer_install.py setup --target vm --timeout 1800 --request-timeout 240
```

**If a default port is occupied before a new VM starts**, free the port or set
`--ssh-port` or `--https-port` on setup. The defaults are 2222 for SSH and 8443
for HTTPS.

**To stop the VM and keep its data**, run the following command. Rerun setup
with the same options to start it again.

```sh
python3 scripts/customer_vm.py stop --vm-dir "$HOME/.cache/company2-vm/analytics"
```

**To start over with a fresh VM**, run the stop command above if the VM is
running, then permanently delete the stopped VM from the original extracted
release folder:

```sh
python3 scripts/customer_vm.py delete --vm-dir "$HOME/.cache/company2-vm/analytics" --confirm-delete
```

Stopping the VM releases its SSH and HTTPS ports. Deleting it removes the disk,
including Kubernetes and both databases, and the saved setup and registry
credentials for that VM. On macOS, run delete as the user who installed the VM.
It removes the current VM certificate and its trust setting from your login
keychain. Approve the macOS prompt if it appears. If keychain cleanup fails,
the VM files are kept so you can retry. Remove any browser-specific certificate
exception in that browser. If you used a custom `--config` path during setup,
pass the same path to `delete`. Then rerun setup to create a fresh VM.

## Optional live camera

Provide one reachable network camera supporting the VAPIX WebSocket scene metadata
API and RTSP video. Enable scene metadata and the stream on the chosen channel.
Record the camera model, firmware and settings for troubleshooting. The host or
VM must reach the camera over HTTPS/WebSocket (normally port 443) and RTSP
(normally port 554). Enable certificate verification for the metadata connection.

Replace the configuration's empty `cameras` array with:

```json
[
  {
    "host": "192.168.0.90",
    "username": "customer-camera-user",
    "password": "customer-camera-password",
    "verify_tls": true,
    "channel_id": 1,
    "topic": "com.axis.scene.frame.v1"
  }
]
```

Set `camera_id` to the installation's stable camera UUID, then rerun `deploy`.
Camera credentials are stored in a separate Kubernetes Secret. Deployment of
the ingestion pod does not establish that the camera is reachable or emits
metadata. Check incoming observations in the dashboard and play an anomaly clip
while its video is still in the rolling buffer. Video expires as the buffer
rolls over or when the video service restarts.

A configured camera gets verified HTTPS snapshots by default. For a private
CA, point `camera_snapshot_ca_file` to the issuing CA PEM on the installer
host. The installer mounts the CA read-only in ingestion. The certificate
must cover the configured camera host or IP. Keep `verify_tls` enabled for
snapshots. Verify the snapshot URL listed by `/api/cameras` and the image in
**Zones & Lines**.

K3s enforces Kubernetes NetworkPolicy. The installer creates a policy allowing snapshot traffic into ingestion only from Part 3
pods in the same namespace.

Set `camera_snapshots` to `false` to disable snapshots. To disconnect live
ingestion, restore an empty `cameras` array and rerun `deploy`.

## Stop, restart and uninstall

Run these commands where you run `status`. On a dedicated host, prefix each
command with `sudo env KUBECONFIG=/etc/rancher/k3s/k3s.yaml`. On a managed VM,
run them in the guest shell from `~/analytics-release` with
`KUBECONFIG="$HOME/.kube/config"`.

```sh
python3 scripts/customer_install.py stop
python3 scripts/customer_install.py start
```

Stop scales application workloads down before databases; PVCs and credentials
remain. Start reapplies the configured release and restores one replica per
workload. Use the same configuration. Do not stop during a replay or deployment.

```sh
python3 scripts/customer_install.py uninstall --confirm analytics-system
```

This removes installer-managed workloads, Services, Jobs and ConfigMaps while
retaining the namespace, database PVCs and Secrets. Reinstall with the original
config to reconnect to those volumes.

**Destructive removal:**

```sh
python3 scripts/customer_install.py uninstall --confirm analytics-system --delete-data
```

This deletes the entire dedicated namespace, including both database PVCs,
Secrets and any other resources added there. StorageClass reclaim policy governs
underlying disk deletion. It is not a normal update/restart. Reinitializing after
this operation discards stored results; there is no automatic demo reset.

If an earlier release installed Camera Analytics into a Kubernetes cluster you
operate, setup no longer offers that destination. Keep the saved config and
manage that installation with `deploy`, `status`, `stop`, `start`, and
`uninstall`, adding `--context YOUR_CONTEXT` to each command.

See the [release notes](../RELEASE_NOTES.md) for platform and verification status.
