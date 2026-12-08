#!/usr/bin/env python3
"""Prepare an isolated Ubuntu VM for installation tests."""

import argparse
from datetime import datetime, timedelta, timezone
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shlex
import shutil
import socket
import ssl
import subprocess
import sys
import tempfile
import time
from uuid import uuid4

K3S_VERSION = "v1.34.13+k3s1"
QEMU_SYSTEM = {"amd64": "qemu-system-x86_64", "arm64": "qemu-system-aarch64"}
ARM_UEFI = "/usr/share/AAVMF/AAVMF_CODE.fd"
IMAGE_BASE = "https://cloud-images.ubuntu.com/noble/current"
USER = "tester"
VM_MARKER = ".customer-test-vm"
# Compatibility with VM directories created before the generic naming.
LEGACY_VM_MARKER = ".axis-test-vm"


def run(command, **kwargs):
    return subprocess.run(command, check=True, **kwargs)


def apt_install(packages, *, privilege):
    if privilege and not shutil.which(privilege[0]):
        raise RuntimeError("Installing missing system packages requires sudo.")
    run([*privilege, "apt-get", "update"])
    run([*privilege, "apt-get", "install", "-y", *packages])


def required_tools(
    install=False, *, architecture="amd64", guided=False, privilege=("sudo",)
):
    qemu = QEMU_SYSTEM[architecture]
    system = platform.system()
    tools = {
        qemu: "qemu-system-arm"
        if architecture == "arm64"
        else "qemu-system-x86",
        "qemu-img": "qemu-utils",
        "xorriso": "xorriso",
        "ssh": "openssh-client",
        "ssh-keygen": "openssh-client",
        "scp": "openssh-client",
        "curl": "curl",
    }
    if guided:
        tools.update(rsync="rsync", openssl="openssl")
    if architecture == "arm64" and system == "Linux":
        tools[ARM_UEFI] = "qemu-efi-aarch64"

    def available(tool):
        return Path(tool).is_file() if tool == ARM_UEFI else shutil.which(tool)

    missing = [tool for tool in tools if not available(tool)]
    if not missing:
        return
    if system == "Darwin":
        formulas = {
            qemu: "qemu",
            "qemu-img": "qemu",
            "xorriso": "xorriso",
            "rsync": "rsync",
        }
        system_tools = [tool for tool in missing if tool not in formulas]
        if guided and system_tools:
            raise RuntimeError(
                "Restore these macOS system tools: " + ", ".join(system_tools)
            )
        packages = (
            list(dict.fromkeys(formulas[tool] for tool in missing))
            if guided
            else ["qemu", "xorriso"]
        )
        command = ["brew", "install", *packages]
        manager = "brew"
    elif system == "Linux" and shutil.which("apt-get"):
        packages = list(dict.fromkeys(tools[tool] for tool in missing))
        command = [*privilege, "apt-get", "install", "-y", *packages]
        manager = "apt-get"
    else:
        raise RuntimeError("Install these host tools: " + ", ".join(missing))
    if not install:
        raise RuntimeError(
            "Missing host tools: "
            + ", ".join(missing)
            + ". Run "
            + shlex.join(command)
            + ", or pass --install-host-tools to up."
        )
    if not shutil.which(manager):
        raise RuntimeError(f"Install {manager} first, then rerun.")
    if guided:
        print("Installing missing VM tools: " + ", ".join(missing), flush=True)
    if manager == "apt-get":
        apt_install(packages, privilege=privilege)
    else:
        run(command)
    remaining = [tool for tool in tools if not available(tool)]
    if remaining:
        raise RuntimeError("Still missing: " + ", ".join(remaining))


def readiness(timeout=600, *, ingress=False):
    deployments = "coredns local-path-provisioner" + (
        " traefik" if ingress else ""
    )
    return f"""wait_for_resource() {{
  local found
  local deadline=$((SECONDS + {timeout}))
  while (( SECONDS < deadline )); do
    if found=$(kubectl get "$@" -o name --request-timeout=10s 2>/dev/null) \\
        && [ -n "$found" ]; then
      return 0
    fi
    sleep 2
  done
  echo "Timed out waiting for Kubernetes resource creation: $*" >&2
  return 1
}}
wait_for_resource node
kubectl wait --for=condition=Ready node --all --timeout={timeout}s
for deployment in {deployments}; do
  if [[ "$deployment" == traefik ]]; then
    echo "Waiting for the Traefik CRD job…"
    wait_for_resource job helm-install-traefik-crd -n kube-system
    kubectl wait --for=condition=Complete job/helm-install-traefik-crd \\
      -n kube-system --timeout={timeout}s
  fi
  wait_for_resource deployment "$deployment" -n kube-system
  kubectl rollout status deployment/"$deployment" \\
    -n kube-system --timeout={timeout}s
done
"""


def bootstrap(version, *, ingress=False):
    setting = "INSTALL_K3S_VERSION=" + shlex.quote(version or K3S_VERSION)
    return f"""#!/bin/bash
set -euo pipefail
swapoff -a
if command -v k3s >/dev/null && systemctl cat k3s >/dev/null 2>&1; then
  echo "Keeping existing K3s installation."
  systemctl start k3s
else
  curl --fail --location --retry 3 https://get.k3s.io -o /root/install-k3s.sh
  env {setting} sh /root/install-k3s.sh server
fi
install -d -m 700 -o {USER} -g {USER} /home/{USER}/.kube
install -m 600 -o {USER} -g {USER} \\
  /etc/rancher/k3s/k3s.yaml /home/{USER}/.kube/config
kube_export='export KUBECONFIG="$HOME/.kube/config"'
if ! grep -qxF "$kube_export" /home/{USER}/.bashrc; then
  printf '\\n%s\\n' "$kube_export" >> /home/{USER}/.bashrc
fi
export KUBECONFIG=/home/{USER}/.kube/config
{readiness(ingress=ingress)}
{{
  cat /etc/os-release
  uname -m
  python3 --version
  k3s --version
  kubectl version
  kubectl get nodes -o wide
  kubectl get storageclass
}} > /var/log/company2-vm-prerequisites.txt
"""


def cloud_config(public_key, version, *, ingress=False):
    return {
        "hostname": "analytics-install-test",
        "ssh_pwauth": False,
        "disable_root": True,
        "users": [
            {
                "name": USER,
                "groups": ["sudo"],
                "shell": "/bin/bash",
                "sudo": ["ALL=(ALL) NOPASSWD:ALL"],
                "lock_passwd": True,
                "ssh_authorized_keys": [public_key],
            }
        ],
        "package_update": True,
        "packages": ["curl", "ca-certificates", "python3", "tzdata", "rsync"],
        "write_files": [
            {
                "path": "/usr/local/sbin/prepare-customer-vm.sh",
                "permissions": "0700",
                "owner": "root:root",
                "content": bootstrap(version, ingress=ingress),
            }
        ],
        "runcmd": [["bash", "/usr/local/sbin/prepare-customer-vm.sh"]],
    }


def sha256(path):
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def download(url, path):
    partial = path.with_suffix(path.suffix + ".partial")
    run(
        [
            "curl",
            "--fail",
            "--location",
            "--retry",
            "3",
            "--output",
            str(partial),
            url,
        ]
    )
    partial.replace(path)


def prepare(directory, args, *, architecture="amd64"):
    disk = directory / "disk.qcow2"
    settings = directory / "vm.json"
    pending_settings = settings.with_suffix(".pending")
    if disk.exists() and pending_settings.is_file() and not settings.exists():
        pending_settings.replace(settings)
    if settings.exists():
        saved = json.loads(settings.read_text())
        if not disk.exists() or not (directory / "seed.iso").exists():
            raise RuntimeError("VM state is incomplete; use a new --vm-dir.")
        if architecture != saved.get("architecture", "amd64"):
            raise RuntimeError(
                "Existing VM has a different architecture; use a new --vm-dir."
            )
        if args.k3s_version and args.k3s_version != saved["k3s_version"]:
            raise RuntimeError(
                "Existing VM has different K3s settings; use a new --vm-dir."
            )
        return saved
    if disk.exists():
        raise RuntimeError("An incomplete VM disk exists; use a new --vm-dir.")
    image = f"noble-server-cloudimg-{architecture}.img"
    base = directory / image
    sums = directory / "SHA256SUMS"
    recorded = directory / (
        "image-arm64.sha256" if architecture == "arm64" else "image.sha256"
    )
    if not recorded.exists():
        download(IMAGE_BASE + "/SHA256SUMS", sums)
        expected = next(
            (
                line.split()[0]
                for line in sums.read_text().splitlines()
                if line.split() and line.split()[-1].lstrip("*") == image
            ),
            None,
        )
        if not expected or not re.fullmatch(r"[0-9a-f]{64}", expected):
            raise RuntimeError(
                "Ubuntu checksum file does not contain the expected image."
            )
        recorded.write_text(expected + "\n")
    expected = recorded.read_text().strip()
    if not base.exists():
        download(IMAGE_BASE + "/" + image, base)
    if sha256(base) != expected:
        raise RuntimeError(
            "Ubuntu image checksum mismatch; use a new --vm-dir to retry."
        )
    key = directory / "id_ed25519"
    if not key.exists():
        run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(key)])
    user_data = directory / "user-data"
    user_data.write_text(
        "#cloud-config\n"
        + json.dumps(
            cloud_config(
                key.with_suffix(".pub").read_text().strip(),
                args.k3s_version,
                ingress=bool(getattr(args, "https_port", None)),
            ),
            indent=2,
        )
        + "\n"
    )
    metadata = directory / "meta-data"
    metadata.write_text(
        json.dumps(
            {
                "instance-id": "analytics-" + uuid4().hex,
                "local-hostname": "analytics-install-test",
            }
        )
    )
    run(
        [
            "xorriso",
            "-as",
            "mkisofs",
            "-quiet",
            "-output",
            str(directory / "seed.iso"),
            "-volid",
            "cidata",
            "-joliet",
            "-rock",
            str(user_data),
            str(metadata),
        ]
    )
    saved = {
        "architecture": architecture,
        "ssh_port": args.ssh_port,
        "memory_mb": args.memory_mb,
        "cpus": args.cpus,
        "k3s_version": args.k3s_version,
        "image_sha256": expected,
        "disk_gb": args.disk_gb,
    }
    if port := getattr(args, "https_port", None):
        saved["https_port"] = port
    pending_settings.write_text(json.dumps(saved, indent=2) + "\n")
    partial_disk = disk.with_suffix(".partial")
    run(
        [
            "qemu-img",
            "create",
            "-f",
            "qcow2",
            "-F",
            "qcow2",
            "-b",
            str(base),
            str(partial_disk),
            f"{args.disk_gb}G",
        ]
    )
    partial_disk.replace(disk)
    pending_settings.replace(settings)
    return saved


def owns_vm_directory(directory):
    return any(
        marker.is_file() and not marker.is_symlink()
        for marker in (directory / VM_MARKER, directory / LEGACY_VM_MARKER)
    )


def vm_directory(directory):
    marker = directory / VM_MARKER
    if (
        directory.exists()
        and any(directory.iterdir())
        and not owns_vm_directory(directory)
    ):
        raise RuntimeError("Use an empty --vm-dir dedicated to this test VM.")
    directory.mkdir(parents=True, exist_ok=True, mode=0o700)
    directory.chmod(0o700)
    marker.touch(exist_ok=True)


def running(directory):
    pidfile = directory / "qemu.pid"
    if pidfile.exists():
        try:
            pid = int(pidfile.read_text().strip())
            if pid > 0:
                os.kill(pid, 0)
                return True
        except PermissionError:
            return True
        except (ValueError, ProcessLookupError):
            pass
    monitor = directory / "qmp.sock"
    if not monitor.exists():
        return False
    # Older VMs have no PID file. Inspect the socket owner without
    # opening another QMP client. The monitor can be busy during boot.
    if shutil.which("lsof"):
        result = subprocess.run(
            ["lsof", "-t", str(monitor)],
            capture_output=True,
            text=True,
            timeout=10,
            check=False,
        )
        if result.returncode == 0 and any(
            value.isdigit() and int(value) > 0
            for value in result.stdout.split()
        ):
            return True
    try:
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as connection:
            connection.settimeout(2)
            connection.connect(str(monitor))
        return True
    except OSError:
        return False


def host_architecture():
    machine = platform.machine().lower()
    return {"aarch64": "arm64", "x86_64": "amd64"}.get(machine, machine)


def qemu_command(directory, settings):
    architecture = settings.get("architecture", "amd64")
    arm = architecture == "arm64"
    native = architecture == host_architecture()
    system = platform.system()
    if (
        native
        and system == "Linux"
        and os.access("/dev/kvm", os.R_OK | os.W_OK)
    ):
        accelerator, cpu = "kvm", "host"
    elif native and system == "Darwin":
        accelerator, cpu = "hvf", "host"
    else:
        accelerator, cpu = "tcg,thread=multi", "max"

    def escape(path):
        return str(path).replace(",", ",,")

    forward = f"user,id=net0,hostfwd=tcp:127.0.0.1:{settings['ssh_port']}-:22"
    if port := settings.get("https_port"):
        forward += f",hostfwd=tcp:127.0.0.1:{port}-:443"
    firmware = []
    if arm:
        firmware = [
            "-bios",
            "edk2-aarch64-code.fd" if system == "Darwin" else ARM_UEFI,
        ]
    return [
        QEMU_SYSTEM[architecture],
        "-machine",
        "virt" if arm else "q35",
        *firmware,
        "-accel",
        accelerator,
        "-cpu",
        cpu,
        "-m",
        str(settings["memory_mb"]),
        "-smp",
        str(settings["cpus"]),
        "-drive",
        "file=" + escape(directory / "disk.qcow2") + ",if=virtio,format=qcow2",
        "-drive",
        "file="
        + escape(directory / "seed.iso")
        + ",if=virtio,format=raw,readonly=on",
        "-netdev",
        forward,
        "-device",
        "virtio-net-pci,netdev=net0",
        "-display",
        "none",
        "-pidfile",
        str(directory / "qemu.pid"),
        "-serial",
        "file:" + str(directory / "console.log"),
        "-monitor",
        "none",
        "-qmp",
        "unix:" + escape(directory / "qmp.sock") + ",server=on,wait=off",
    ]


def ssh_command(directory, settings, tty=False):
    command = [
        "ssh",
        "-i",
        str(directory / "id_ed25519"),
        "-p",
        str(settings["ssh_port"]),
        "-o",
        "IdentitiesOnly=yes",
        "-o",
        "BatchMode=yes",
        "-o",
        "ConnectTimeout=20",
        "-o",
        "StrictHostKeyChecking=accept-new",
        "-o",
        "UserKnownHostsFile=" + str(directory / "known_hosts"),
    ]
    if tty:
        command.append("-t")
    return command


def up(directory, settings, timeout):
    process = None
    if not running(directory):
        check_ports(settings["ssh_port"], settings.get("https_port"))
        (directory / "qmp.sock").unlink(missing_ok=True)
        with (directory / "qemu.log").open("a") as log:
            process = subprocess.Popen(
                qemu_command(directory, settings),
                stdin=subprocess.DEVNULL,
                stdout=log,
                stderr=log,
                start_new_session=True,
            )
        time.sleep(1)
        if process.poll() is not None:
            raise RuntimeError(
                "QEMU exited; inspect " + str(directory / "qemu.log")
            )
    message = "Waiting for Ubuntu SSH."
    guest = settings.get("architecture", "amd64")
    host = host_architecture()
    if guest != host:
        message += f" {guest} emulation on {host} can be slow."
    print(message, flush=True)
    deadline = time.monotonic() + timeout
    next_progress = time.monotonic() + 30
    while time.monotonic() < deadline:
        try:
            result = subprocess.run(
                ssh_command(directory, settings)
                + [f"{USER}@127.0.0.1", "true"],
                capture_output=True,
                timeout=30,
                check=False,
            )
            if result.returncode == 0:
                break
        except subprocess.TimeoutExpired:
            # A guest can accept TCP before sshd finishes starting.
            pass
        alive = process.poll() is None if process else running(directory)
        if not alive:
            raise RuntimeError(
                "QEMU exited; inspect console.log and qemu.log."
            )
        if time.monotonic() >= next_progress:
            print("QEMU is running; still waiting for guest SSH…", flush=True)
            next_progress = time.monotonic() + 30
        time.sleep(5)
    else:
        raise RuntimeError(
            "Timed out waiting for SSH; VM is left running. Inspect "
            "console.log."
        )
    print(
        "SSH ready. Waiting for Ubuntu packages and Kubernetes setup…",
        flush=True,
    )
    remaining = max(1, int(deadline - time.monotonic()))
    try:
        run(
            ssh_command(directory, settings)
            + [f"{USER}@127.0.0.1", "cloud-init status --wait --long"],
            timeout=remaining,
        )
    except subprocess.CalledProcessError:
        if not (directory / "repair-completed").exists():
            print(
                "Inspect cloud-init logs; use repair for an explicit "
                "prerequisite retry on this existing VM.",
                file=sys.stderr,
            )
            raise
        print(
            "cloud-init retains historical errors. Rechecking prerequisites "
            "after the explicit repair.",
            flush=True,
        )
        run(
            ssh_command(directory, settings)
            + [
                f"{USER}@127.0.0.1",
                "env KUBECONFIG=/home/tester/.kube/config bash -s",
            ],
            input="set -euo pipefail\n"
            + readiness(ingress=bool(settings.get("https_port"))),
            text=True,
            timeout=remaining,
        )
    result = run(
        ssh_command(directory, settings)
        + [f"{USER}@127.0.0.1", "cat /var/log/company2-vm-prerequisites.txt"],
        capture_output=True,
        timeout=30,
    )
    (directory / "prerequisites.txt").write_bytes(result.stdout)
    print(result.stdout.decode(), end="")
    print("VM prerequisites ready.", flush=True)


def check_ports(*ports):
    for port in filter(None, ports):
        try:
            with socket.socket() as check:
                check.bind(("127.0.0.1", port))
        except OSError as exc:
            raise RuntimeError(
                f"Cannot bind VM loopback port {port}: {exc}."
            ) from exc


def check_setup_directory(directory, https_port, ssh_port, architecture):
    if len(os.fsencode(directory / "qmp.sock")) > 100:
        raise RuntimeError("Use a shorter --vm-dir (UNIX socket path limit).")
    if (
        directory.exists()
        and any(directory.iterdir())
        and not owns_vm_directory(directory)
    ):
        raise RuntimeError("Use an empty or managed --vm-dir.")
    settings = directory / "vm.json"
    if settings.exists():
        saved = json.loads(settings.read_text())
        if saved.get("architecture", "amd64") != architecture:
            raise RuntimeError(
                "Existing VM has a different architecture; use a new --vm-dir."
            )
        if (
            saved.get("https_port") != https_port
            or saved["ssh_port"] != ssh_port
            or saved["k3s_version"] != K3S_VERSION
        ):
            raise RuntimeError(
                "Existing VM has incompatible forwarding or K3s settings. "
                "Select a new --vm-dir."
            )


def localhost_certificate(directory):
    from customer_install import validate_endpoint_certificate

    cert = directory / "localhost.crt"
    key = directory / "localhost.key"
    replacing = cert.is_file()
    if replacing and key.is_file():
        try:
            validate_endpoint_certificate(
                cert.read_bytes(), key.read_bytes(), "localhost"
            )
        except (RuntimeError, ssl.SSLError):
            pass
        else:
            return cert, key
    with tempfile.TemporaryDirectory(dir=directory) as folder:
        temporary = Path(folder)
        # An emulated guest can lag behind the workstation during boot.
        start = datetime.now(timezone.utc) - timedelta(days=1)
        request = temporary / "request.pem"
        run(
            [
                "openssl",
                "req",
                "-new",
                "-newkey",
                "rsa:2048",
                "-nodes",
                "-subj",
                "/CN=localhost",
                "-keyout",
                str(temporary / key.name),
                "-out",
                str(request),
            ],
            capture_output=True,
        )
        (temporary / "index").touch()
        (temporary / "serial").write_text("01\n")
        config = temporary / "openssl.conf"
        config.write_text(
            "[ca]\ndefault_ca = local\n[local]\ndatabase = index\n"
            "serial = serial\nnew_certs_dir = .\ndefault_md = sha256\n"
            "policy = names\nx509_extensions = server\n"
            "[names]\ncommonName = supplied\n"
            "[server]\nsubjectAltName = DNS:localhost\n"
            "basicConstraints = critical,CA:FALSE\n"
            "keyUsage = critical,digitalSignature,keyEncipherment\n"
            "extendedKeyUsage = serverAuth\n"
        )
        run(
            [
                "openssl",
                "ca",
                "-batch",
                "-selfsign",
                "-notext",
                "-config",
                config.name,
                "-keyfile",
                key.name,
                "-in",
                request.name,
                "-out",
                cert.name,
                "-startdate",
                start.strftime("%Y%m%d%H%M%SZ"),
                "-days",
                "365",
            ],
            cwd=temporary,
            capture_output=True,
        )
        (temporary / key.name).chmod(0o600)
        (temporary / key.name).replace(key)
        (temporary / cert.name).replace(cert)
    if replacing:
        print(
            f"Replaced the localhost certificate. Remove the old trust entry "
            f"or browser exception and trust {cert} for localhost."
        )
    return cert, key


def transfer(ssh, target, source, destination, *, files=None):
    command = ["rsync", "-rt", "--partial", "-e", shlex.join(ssh)]
    options = {}
    if files is not None:
        if any(
            Path(name).is_absolute()
            or ".." in Path(name).parts
            or "\n" in name
            or "\r" in name
            or name.startswith(("#", ";"))
            for name in files
        ):
            raise RuntimeError("Invalid path in the release inventory.")
        command.append("--files-from=-")
        options["input"] = "\n".join(files).encode() + b"\n"
    run(
        [
            *command,
            str(source) + ("/" if files is not None else ""),
            f"{target}:{destination}",
        ],
        **options,
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "command",
        choices=(
            "up",
            "shell",
            "status",
            "stop",
            "delete",
            "copy",
            "checkpoint",
            "repair",
        ),
    )
    parser.add_argument(
        "--vm-dir",
        type=Path,
        help="VM directory (required for delete; default: setup's VM)",
    )
    parser.add_argument("--install-host-tools", action="store_true")
    parser.add_argument(
        "--confirm-delete",
        action="store_true",
        help="delete: permanently remove the stopped VM and its saved setup",
    )
    parser.add_argument(
        "--config",
        type=Path,
        help="delete: use the same custom config path supplied to setup",
    )
    parser.add_argument(
        "--architecture",
        choices=QEMU_SYSTEM,
        help="up: guest architecture (defaults to the saved VM or amd64)",
    )
    parser.add_argument(
        "--k3s-version",
        help="Exact K3s version; defaults to the qualification version",
    )
    parser.add_argument("--memory-mb", type=int, default=8192)
    parser.add_argument("--cpus", type=int, default=4)
    parser.add_argument("--disk-gb", type=int, default=60)
    parser.add_argument("--ssh-port", type=int, default=2222)
    parser.add_argument("--timeout", type=int, default=3600)
    parser.add_argument(
        "--package",
        type=Path,
        help="copy: transfer this archive without extracting it",
    )
    parser.add_argument(
        "--image-bundle",
        type=Path,
        help="copy: transfer the local image archive to ~/customer-images.tar",
    )
    args = parser.parse_args()
    try:
        if args.k3s_version and not re.fullmatch(
            r"v[0-9]+\.[0-9]+\.[0-9]+\+k3s[0-9]+", args.k3s_version
        ):
            raise RuntimeError("Use an exact version such as v1.34.1+k3s1.")
        if (
            not 1024 <= args.ssh_port <= 65535
            or min(args.memory_mb, args.cpus, args.disk_gb, args.timeout) < 1
        ):
            raise RuntimeError(
                "Use a port between 1024 and 65535 and positive "
                "resource/time values."
            )
        if args.install_host_tools and args.command != "up":
            raise RuntimeError("--install-host-tools is only valid with up.")
        if args.architecture and args.command != "up":
            raise RuntimeError("--architecture is only valid with up.")
        if args.image_bundle and args.command != "copy":
            raise RuntimeError("--image-bundle is only valid with copy.")
        from customer_setup import VM_DIR

        vm_path = (args.vm_dir or VM_DIR).expanduser()
        directory = vm_path.resolve()
        if args.command == "delete":
            from customer_setup import delete_vm

            if args.vm_dir is None:
                raise RuntimeError("Specify the VM to delete with --vm-dir.")
            if not args.confirm_delete:
                raise RuntimeError(
                    "Pass --confirm-delete to delete the VM and its data."
                )
            if vm_path.is_symlink():
                raise RuntimeError(
                    "Specify the VM directory directly, without a symlink."
                )
            delete_vm(directory, args.config or Path("customer-config.json"))
            return 0
        if args.confirm_delete or args.config is not None:
            raise RuntimeError(
                "--confirm-delete and --config are only valid with delete."
            )
        if len(os.fsencode(directory / "qmp.sock")) > 100:
            raise RuntimeError(
                "Use a shorter --vm-dir (UNIX socket path limit)."
            )
        if args.command == "up":
            from customer_setup import locked

            vm_directory(directory)
            with locked(directory / "setup.lock"):
                architecture = args.architecture
                if architecture is None:
                    for name in ("vm.json", "vm.pending"):
                        path = directory / name
                        if path.is_file():
                            architecture = json.loads(path.read_text()).get(
                                "architecture", "amd64"
                            )
                            break
                architecture = architecture or "amd64"
                required_tools(
                    args.install_host_tools, architecture=architecture
                )
                settings = prepare(directory, args, architecture=architecture)
                up(directory, settings, args.timeout)
            print(
                "Next: python3 scripts/customer_vm.py shell --vm-dir "
                + shlex.quote(str(directory))
            )
            return 0
        if not owns_vm_directory(directory):
            raise RuntimeError(
                "This directory is not an owned test VM; run up first."
            )
        settings = json.loads((directory / "vm.json").read_text())
        if args.command == "checkpoint":
            if running(directory):
                raise RuntimeError(
                    "Stop the VM before creating an offline checkpoint."
                )
            run(
                [
                    "qemu-img",
                    "snapshot",
                    "-c",
                    "prerequisites",
                    str(directory / "disk.qcow2"),
                ]
            )
            print(
                "Offline disk checkpoint created. No automatic "
                "restore/delete is provided."
            )
            return 0
        if not running(directory):
            raise RuntimeError("VM is not running; run up first.")
        command = ssh_command(directory, settings, tty=args.command == "shell")
        target = f"{USER}@127.0.0.1"
        if args.command == "repair":
            print(
                "Retrying prerequisites in the existing VM; preserving "
                "installed K3s and application data.",
                flush=True,
            )
            run(
                command + [target, "sudo bash -s"],
                input=bootstrap(
                    settings["k3s_version"],
                    ingress=bool(settings.get("https_port")),
                ),
                text=True,
                timeout=args.timeout,
            )
            result = run(
                command
                + [target, "cat /var/log/company2-vm-prerequisites.txt"],
                capture_output=True,
                timeout=30,
            )
            (directory / "prerequisites.txt").write_bytes(result.stdout)
            (directory / "repair-completed").write_text(
                "Explicit prerequisite repair completed successfully.\n"
            )
            print(result.stdout.decode(), end="")
            print(
                "Prerequisites repaired. Historical cloud-init errors "
                "remain recorded; no cloud-init state was cleared."
            )
        elif args.command == "shell":
            run(command + [target])
        elif args.command == "status":
            run(
                command
                + [
                    target,
                    "cloud-init status --long && "
                    "env KUBECONFIG=/home/tester/.kube/config kubectl "
                    "get nodes && "
                    "env KUBECONFIG=/home/tester/.kube/config kubectl "
                    "get pods -A",
                ]
            )
        elif args.command == "copy":
            transfers = {
                "candidate.tar.gz": args.package,
                "customer-images.tar": args.image_bundle,
            }
            if not any(transfers.values()) or any(
                path is not None and not path.is_file()
                for path in transfers.values()
            ):
                raise RuntimeError(
                    "copy requires --package or --image-bundle "
                    "pointing to an existing archive."
                )
            scp = [
                "scp",
                "-P",
                str(settings["ssh_port"]),
                "-i",
                str(directory / "id_ed25519"),
                "-o",
                "IdentitiesOnly=yes",
                "-o",
                "StrictHostKeyChecking=accept-new",
                "-o",
                "UserKnownHostsFile=" + str(directory / "known_hosts"),
            ]
            for name, path in transfers.items():
                if path is not None:
                    run(scp + [str(path.resolve()), f"{target}:{name}"])
                    print(f"Archive copied to /home/tester/{name}.")
        elif args.command == "stop":
            result = subprocess.run(
                command + [target, "sudo poweroff"], check=False
            )
            if result.returncode not in (0, 255):
                raise RuntimeError("Guest shutdown command failed.")
            deadline = time.monotonic() + 120
            while running(directory) and time.monotonic() < deadline:
                time.sleep(2)
            if running(directory):
                raise RuntimeError(
                    "VM has not stopped; no forced shutdown was attempted."
                )
            print("VM stopped; disk and Kubernetes data retained.")
        return 0
    except (
        OSError,
        ValueError,
        RuntimeError,
        subprocess.SubprocessError,
        KeyboardInterrupt,
    ) as exc:
        print(
            "ERROR: "
            + (
                "Interrupted; the VM may still be running."
                if isinstance(exc, KeyboardInterrupt)
                else str(exc)
            ),
            file=sys.stderr,
        )
        print(
            "No VM data was deleted. Inspect the VM directory logs; use "
            "a new --vm-dir for a fresh environment.",
            file=sys.stderr,
        )
        return 1


if __name__ == "__main__":
    sys.exit(main())
