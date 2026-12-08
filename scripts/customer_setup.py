"""Install a customer release on a dedicated host or in a managed VM."""

import argparse
import base64
from contextlib import contextmanager
import getpass
import hashlib
import json
import os
from pathlib import Path
import platform
import shlex
import shutil
import ssl
import subprocess
import sys
import tarfile
import time
import warnings
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

import customer_cameras as cameras
import customer_install as install
import customer_resources as resources
import customer_vm as vm

PULL_SECRET = "customer-registry-pull"
# The managed VM deploys inside its guest through this internal route.
GUEST = "vm-guest"
# Video the managed VM's 80 GB disk holds next to the OS, images and the
# two 5 Gi databases; its node offers about 72 GiB.
VM_VIDEO_GIB = 60
VM_DIR = Path.home() / ".cache/company2-vm/analytics"


def add_options(parser):
    group = parser.add_argument_group("setup options")
    group.add_argument("--target", choices=("host", "vm"))
    group.add_argument("--images", choices=("published", "build"))
    group.add_argument("--non-interactive", action="store_true")
    group.add_argument(
        "--skip-demo",
        action="store_true",
        help="Do not check the installation with the camera-free demo",
    )
    group.add_argument(
        "--platform",
        choices=("linux/amd64", "linux/arm64"),
        help="Platform for customer-built images and their managed VM guest",
    )
    group.add_argument(
        "--builder", help="Buildx builder for an on-demand bundle"
    )
    group.add_argument(
        "--registry-auth",
        type=Path,
        help="Docker auth JSON file with read-only credentials",
    )
    group.add_argument(
        "--vm-dir", type=Path, help=f"Managed VM directory (default {VM_DIR})"
    )
    group.add_argument(
        "--ssh-port", type=int, help="VM loopback SSH port (default 2222)"
    )
    group.add_argument(
        "--https-port", type=int, help="VM loopback HTTPS port (default 8443)"
    )
    group.add_argument(
        "--cameras",
        type=Path,
        help="JSON file of live cameras, readable only by you ([] for none)",
    )


def ask(value, label, default=None, *, non_interactive=False, choices=()):
    if value:
        return value
    if non_interactive:
        if default is None:
            install.fail(f"Missing {label}. Supply it before running setup.")
        return default
    options = f" ({'/'.join(choices)})" if choices else ""
    hint = f" [{default}]" if default is not None else ""
    while True:
        answer = input(f"{label}{options}{hint}: ").strip() or default
        if answer is not None and (not choices or answer in choices):
            return answer


@contextmanager
def locked(path):
    flags = os.O_CREAT | os.O_RDWR | getattr(os, "O_NOFOLLOW", 0)
    descriptor = os.open(path, flags, 0o600)
    with os.fdopen(descriptor, "w") as stream:
        try:
            if os.name == "nt":
                import msvcrt

                msvcrt.locking(stream.fileno(), msvcrt.LK_NBLCK, 1)
            else:
                import fcntl

                fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except (BlockingIOError, PermissionError):
            install.fail("Setup is already running for this installation.")
        # A delete may have removed the lock while we were acquiring it.
        if not os.path.samestat(os.fstat(stream.fileno()), path.stat()):
            install.fail("The installation lock changed. Retry the command.")
        yield


def setup_files(config):
    return tuple(
        config.with_name(config.name + suffix)
        for suffix in (".setup.json", ".registry.json", ".lock")
    )


def remove_vm_browser_trust(certificate):
    if platform.system() != "Darwin" or not certificate.exists():
        return
    if os.geteuid() == 0:
        install.fail("Run delete as the macOS user who installed the VM.")
    if certificate.is_symlink() or not certificate.is_file():
        install.fail("The VM certificate must be a regular file.")
    keychain = Path.home() / "Library/Keychains/login.keychain-db"
    if not keychain.exists():
        return
    der = ssl.PEM_cert_to_DER_cert(certificate.read_text())
    fingerprint = hashlib.sha256(der).hexdigest().upper()
    security = "/usr/bin/security"
    listing = subprocess.run(
        [
            security,
            "find-certificate",
            "-a",
            "-Z",
            "-c",
            "localhost",
            keychain,
        ],
        check=True,
        stdout=subprocess.PIPE,
        text=True,
    )
    if f"SHA-256 hash: {fingerprint}" in listing.stdout.splitlines():
        subprocess.run(
            [
                security,
                "delete-certificate",
                "-t",
                "-Z",
                fingerprint,
                keychain,
            ],
            check=True,
        )


def delete_vm(directory, config):
    config = config.expanduser().resolve()
    if config.is_relative_to(directory) or Path.cwd().is_relative_to(
        directory
    ):
        install.fail("Run delete from outside the VM directory.")
    if directory.exists() and not vm.owns_vm_directory(directory):
        install.fail("This directory is not an owned test VM.")
    state, auth, lock = setup_files(config)
    with locked(lock):
        if state.is_symlink() or (state.exists() and not state.is_file()):
            install.fail("The saved VM setup state must be a regular file.")
        if state.exists():
            marker = install.read_json(state)
            if (
                not isinstance(marker, dict)
                or config.exists()
                or marker.get("target") != "vm"
                or marker.get("vm_dir") != str(directory)
            ):
                install.fail("The saved setup does not belong to this VM.")
            if auth.is_dir():
                install.fail("The saved registry credentials must be a file.")
        if directory.exists():
            if not vm.owns_vm_directory(directory):
                install.fail("This directory is not an owned test VM.")
            with locked(directory / "setup.lock"):
                if (directory / "setup.json").exists() and not state.exists():
                    install.fail(
                        "Run delete from the original release folder with "
                        "the same --config path used by setup."
                    )
                if vm.running(directory):
                    install.fail("Stop the VM before deleting it.")
                remove_vm_browser_trust(directory / "localhost.crt")
                shutil.rmtree(directory)
        if state.exists():
            auth.unlink(missing_ok=True)
            cameras.files(config)[0].unlink(missing_ok=True)
            state.unlink()
        if not config.exists() and not auth.exists():
            lock.unlink()
    print(f"VM and its saved setup removed: {directory}")


def registry_auth(args, config, private, saved):
    if args.image_bundle:
        if args.registry_auth:
            install.fail(
                "Local bundles pull database images "
                "without registry credentials."
            )
        return None
    if not (args.registry_auth or saved.is_file() or private):
        return None
    registries = {
        ref.split("/", 1)[0].lower()
        for name, ref in config["images"].items()
        if name not in resources.DATABASES
    }
    if args.registry_auth or saved.is_file():
        source = args.registry_auth or saved
        data = install.read_json(source)
        auths = data.get("auths") if isinstance(data, dict) else None
    else:
        if args.non_interactive:
            install.fail("Private images require --registry-auth.")
        auths = {}
        for registry in sorted(registries):
            print(f"Enter a read-only pull credential for {registry}.")
            username = ask(None, "Registry username")
            with warnings.catch_warnings():
                warnings.simplefilter("error", getpass.GetPassWarning)
                try:
                    token = getpass.getpass("Registry token: ")
                except getpass.GetPassWarning:
                    install.fail("Use a terminal or supply --registry-auth.")
            if not token:
                install.fail("Supply a registry token.")
            auths[registry] = {
                "auth": base64.b64encode(
                    f"{username}:{token}".encode()
                ).decode()
            }
    if not isinstance(auths, dict):
        install.fail("Registry auth JSON requires an auths object.")
    scoped = {}
    for registry in sorted(registries):
        entry = auths.get(registry, {})
        encoded = entry.get("auth") if isinstance(entry, dict) else None
        try:
            username, token = base64.b64decode(
                encoded or "", validate=True
            ).split(b":", 1)
        except (ValueError, TypeError):
            install.fail(f"Supply a Docker auth entry for {registry}.")
        if not username or not token:
            install.fail(f"Supply a Docker auth entry for {registry}.")
        scoped[registry] = {"auth": encoded}
    return {"auths": scoped}


def select(args, endpoint, saved):
    interactive = not args.non_interactive
    if saved.get("target") == "cluster":
        install.fail(
            "This config belongs to an existing-cluster installation, which "
            "setup no longer offers. Manage it with deploy, status, stop, "
            "start, or uninstall and --context."
        )
    if args.bootstrap:
        install.fail("Setup does not use --bootstrap.")
    if args.target == GUEST:
        if not args.context:
            install.fail("VM guest setup requires --context.")
    elif args.context:
        install.fail("Setup does not use --context.")
    else:
        args.target = ask(
            args.target,
            "Destination (--target)",
            saved.get("target", "host"),
            non_interactive=not interactive,
            choices=("host", "vm"),
        )
    args.images = ask(
        args.images,
        "Image source (--images)",
        saved.get("images", "published"),
        non_interactive=not interactive,
        choices=("published", "build"),
    )
    if args.target != "vm" and (args.ssh_port is not None or args.vm_dir):
        install.fail("--ssh-port and --vm-dir apply to the managed VM.")
    if args.image_pull_secret or endpoint.get("tls_secret"):
        install.fail(
            "Setup creates its own pull and TLS Secrets. "
            "Omit --image-pull-secret and --tls-secret."
        )
    if args.target == "vm":
        if endpoint or args.image_inventory:
            install.fail(
                "VM setup supplies localhost TLS and uses bundles for builds."
            )
        args.vm_dir = args.vm_dir or Path(saved.get("vm_dir") or VM_DIR)
        if args.https_port is None:
            args.https_port = saved.get("port") or 8443
        if args.ssh_port is None:
            args.ssh_port = saved.get("ssh_port", 2222)
        if (
            not 1024 <= args.https_port <= 65535
            or not 1024 <= args.ssh_port <= 65535
            or args.https_port == args.ssh_port
        ):
            install.fail("Choose distinct high ports for VM HTTPS and SSH.")
    else:
        previous = saved.get("endpoint", {})
        if args.https_port is None and "https_port" in previous:
            args.https_port = previous["https_port"]
        if args.target == "host" and args.https_port is not None:
            install.fail("Dedicated hosts serve dashboard HTTPS on port 443.")
        endpoint["host"] = ask(
            endpoint.get("host"),
            "Dashboard hostname (--host)",
            previous.get("host"),
            non_interactive=not interactive,
        )
        if (
            endpoint.get(
                "ingress_class", previous.get("ingress_class", "traefik")
            )
            != "traefik"
        ):
            install.fail("Setup uses the Traefik ingress class.")
        if args.https_port is not None:
            endpoint["https_port"] = args.https_port
        for field, label in (
            ("certificate_file", "TLS certificate chain (--certificate-file)"),
            ("key_file", "TLS private key (--key-file)"),
        ):
            value = ask(
                endpoint.get(field),
                label,
                previous.get(field),
                non_interactive=not interactive,
            )
            endpoint[field] = (
                value
                if value == previous.get(field)
                else str(Path(value).expanduser().resolve())
            )


def select_build(args, saved):
    if args.images == "published":
        if (
            args.image_inventory
            or args.image_bundle
            or args.builder
            or args.platform
        ):
            install.fail("Build options require --images build.")
        return False
    if not (args.image_inventory or args.image_bundle):
        if saved.get("inventory"):
            args.image_inventory = Path(saved["inventory"])
        elif saved.get("bundle"):
            args.image_bundle = Path(saved["bundle"])
        elif not args.non_interactive:
            mode = ask(
                None,
                "Build here or use a prepared artifact",
                "build",
                choices=("build", "bundle"),
            )
            if mode == "bundle":
                args.image_bundle = Path(
                    ask(None, "Image bundle path", "customer-images.tar")
                )
    if args.image_inventory:
        install.fail("Setup builds images into a local --image-bundle.")
    if args.image_bundle:
        return False
    if args.target == GUEST:
        install.fail("VM guest setup imports the transferred --image-bundle.")
    args.image_bundle = Path(
        "customer-images-arm64.tar"
        if args.target == "vm" and args.platform == "linux/arm64"
        else "customer-images.tar"
    )
    return not args.image_bundle.is_file()


def bundle_config(config, bundle):
    updated = config.copy()
    install.apply_customer_inventory(updated, install.bundle_inventory(bundle))
    if config.get("preloaded_images") and config != updated:
        install.fail("Image bundle differs from the saved installation.")
    config.update(updated, preloaded_images=True)


def cluster_uid(cluster):
    return cluster.run(
        "get", "namespace", "kube-system", "-o", "jsonpath={.metadata.uid}"
    ).stdout.strip() or install.fail(
        "Could not identify the Kubernetes cluster."
    )


def sudo(args):
    if os.geteuid() == 0:
        return ()
    return ("sudo", "-n") if args.non_interactive else ("sudo",)


def host_tools(args, timezone):
    packages = []
    if not shutil.which("curl"):
        packages.append("curl")
    if not Path("/etc/ssl/certs/ca-certificates.crt").is_file():
        packages.append("ca-certificates")
    try:
        ZoneInfo(timezone)
    except ZoneInfoNotFoundError:
        packages.append("tzdata")
    if packages:
        print(
            "Installing missing host packages: " + ", ".join(packages),
            flush=True,
        )
        vm.apt_install(packages, privilege=sudo(args))
    for tool in ("curl", "systemctl", "bash"):
        if not shutil.which(tool):
            install.fail(f"Install {tool} on the Ubuntu host.")


def local_cluster(args, config):
    privilege = sudo(args)
    return install.Cluster(
        config,
        None,
        args.timeout,
        args.request_timeout,
        kubectl=(
            *privilege,
            "k3s",
            "kubectl",
            "--kubeconfig",
            install.LOCAL_KUBECONFIG,
        ),
    )


def local_ca(cluster):
    data = cluster.run(
        "config",
        "view",
        "--minify",
        "--raw",
        "-o",
        "jsonpath={.clusters[0].cluster.certificate-authority-data}",
        sensitive=True,
    ).stdout.strip()
    if not data:
        install.fail("Local K3s kubeconfig is missing its cluster CA.")
    return hashlib.sha256(base64.b64decode(data, validate=True)).hexdigest()


def match_local_cluster(args, cluster, uid):
    try:
        local = local_cluster(args, cluster.config)
        if cluster_uid(local) == uid:
            return local
    except (OSError, RuntimeError):
        pass
    install.fail(
        "The image bundle must be imported on the guest's K3s server."
    )


def deploy_setup(args, config, identity, auth):
    previous = config.get("setup_identity", {})
    privilege = sudo(args)
    if args.target == "host":
        if (
            previous
            and local_ca(local_cluster(args, config)) != previous["cluster_ca"]
        ):
            install.fail("Local K3s differs from the saved installation.")
        subprocess.run(
            [
                *privilege,
                sys.executable,
                str(install.SCRIPT_DIR / "customer_install.py"),
                "bootstrap-host",
                "--timeout",
                str(args.timeout),
            ],
            check=True,
        )
        cluster = local_cluster(args, config)
        cluster.bootstrap = True
        identity["cluster_ca"] = local_ca(cluster)
    else:
        cluster = install.Cluster(
            config, args.context, args.timeout, args.request_timeout
        )
    uid = cluster_uid(cluster)
    if previous and uid != previous["cluster_uid"]:
        install.fail("Kubernetes cluster differs from the saved installation.")
    if not previous:
        config["setup_identity"] = {**identity, "cluster_uid": uid}

    def load_bundle():
        local = (
            cluster
            if args.target == "host"
            else match_local_cluster(args, cluster, uid)
        )
        with tarfile.open(args.image_bundle, "r:") as bundle:
            bundle_config(config, bundle)
            install.import_bundle(local, bundle, k3s=(*privilege, "k3s"))

    try:
        install.deploy(
            cluster,
            setup_config=args.config,
            registry_auth=auth,
            load_bundle=load_bundle if args.image_bundle else None,
        )
    except (RuntimeError, subprocess.SubprocessError):
        cluster.diagnostics()
        raise
    return cluster


def vm_browser_trust(certificate, *, interactive):
    if (
        interactive
        and platform.system() == "Darwin"
        and ask(
            None,
            "Trust the localhost certificate in your macOS login keychain",
            "no",
            choices=("yes", "no"),
        )
        == "yes"
    ):
        try:
            subprocess.run(
                [
                    "/usr/bin/security",
                    "add-trusted-cert",
                    "-r",
                    "trustRoot",
                    "-p",
                    "ssl",
                    "-s",
                    "localhost",
                    "-k",
                    str(Path.home() / "Library/Keychains/login.keychain-db"),
                    str(certificate),
                ],
                check=True,
            )
        except (OSError, subprocess.CalledProcessError) as error:
            print(
                f"Could not configure macOS browser trust: {error}",
                file=sys.stderr,
            )
        else:
            print("VM certificate trusted for localhost.", flush=True)
            return
    print(
        f"Browser trust: follow the VM certificate step for {certificate}.",
        flush=True,
    )


def vm_setup(args, inventory, identity, auth):
    directory = args.vm_dir.expanduser().resolve()
    vm.vm_directory(directory)
    with locked(directory / "setup.lock"):
        install.record_config(directory / "setup.json", identity)
        settings = vm.prepare(
            directory,
            argparse.Namespace(
                k3s_version=vm.K3S_VERSION,
                cpus=4,
                memory_mb=8192,
                disk_gb=80,
                ssh_port=args.ssh_port,
                https_port=args.https_port,
            ),
            architecture=identity.get("vm_architecture", "amd64"),
        )
        vm.up(directory, settings, 3600)
        certificate, key = vm.localhost_certificate(directory)
        remote = vm.ssh_command(directory, settings)
        target = f"{vm.USER}@127.0.0.1"
        vm.run(
            remote
            + [
                target,
                "umask 077; mkdir -p analytics-release analytics-inputs",
            ]
        )
        print("Transferring the release to the VM…", flush=True)
        files = [*inventory["files_sha256"], "release-inventory.json"]
        vm.transfer(
            remote, target, install.ROOT, "analytics-release/", files=files
        )
        vm.transfer(
            remote,
            target,
            directory,
            "analytics-inputs/",
            files=[certificate.name, key.name],
        )
        command = [
            "python3",
            "scripts/customer_install.py",
            "vm-guest-setup",
            "--context",
            "default",
            "--images",
            args.images,
            "--non-interactive",
            "--host",
            "localhost",
            "--certificate-file",
            "../analytics-inputs/localhost.crt",
            "--key-file",
            "../analytics-inputs/localhost.key",
            "--https-port",
            str(args.https_port),
            "--timeout",
            str(args.timeout),
            "--request-timeout",
            str(args.request_timeout),
        ]
        if args.video_retention:
            command.extend(("--video-retention", args.video_retention))
        if args.image_bundle:
            print("Transferring the image bundle to the VM…", flush=True)
            vm.transfer(
                remote,
                target,
                args.image_bundle,
                "analytics-inputs/customer-images.tar",
            )
            command.extend(
                ("--image-bundle", "../analytics-inputs/customer-images.tar")
            )
        if args.live_cameras is not None:
            if args.camera_ca:
                vm.transfer(
                    remote,
                    target,
                    args.camera_ca,
                    "analytics-inputs/camera-ca.pem",
                )
            vm.run(
                remote
                + [
                    target,
                    "umask 077; cd analytics-inputs && cat > cameras.tmp"
                    " && mv cameras.tmp cameras.json",
                ],
                input=cameras.guest_input(args.live_cameras, args.camera_ca),
                text=True,
            )
            command.extend(("--cameras", "../analytics-inputs/cameras.json"))
        if auth:
            vm.run(
                remote
                + [
                    target,
                    "umask 077; cat > analytics-inputs/auth.tmp && "
                    "mv analytics-inputs/auth.tmp analytics-inputs/auth.json",
                ],
                input=json.dumps(auth),
                text=True,
            )
            command.extend(
                ("--registry-auth", "../analytics-inputs/auth.json")
            )
        vm.run(
            remote
            + [
                target,
                'cd analytics-release && KUBECONFIG="$HOME/.kube/config" '
                + shlex.join(command),
            ]
        )
        check = {
            "endpoint": {
                "host": "localhost",
                "login": "disabled",
                "certificate_file": str(certificate),
                "https_port": args.https_port,
            }
        }
        deadline = time.monotonic() + args.request_timeout
        while True:
            try:
                install.check_dashboard_access(check, args.https_port)
                break
            except RuntimeError:
                if time.monotonic() >= deadline:
                    raise
                time.sleep(2)
        print(f"Dashboard: https://localhost:{args.https_port}/", flush=True)
        vm_browser_trust(certificate, interactive=not args.non_interactive)
        if not args.skip_demo:
            vm.run(
                remote
                + [
                    target,
                    'cd analytics-release && KUBECONFIG="$HOME/.kube/config" '
                    + shlex.join(
                        [
                            "python3",
                            "scripts/customer_install.py",
                            "replay",
                            "--smoke-test",
                            "--timeout",
                            str(args.timeout),
                            "--request-timeout",
                            str(args.request_timeout),
                        ]
                    ),
                ]
            )


def setup(args, endpoint):
    args.config = args.config.expanduser().resolve()
    vm_state, auth_file, lock = setup_files(args.config)
    with locked(lock):
        inventory = install.read_json(install.ROOT / "release-inventory.json")
        config = install.new_config(args.video_retention)
        install.verify_release(config)
        saved_config = (
            install.read_json(args.config) if args.config.exists() else None
        )
        if saved_config and "setup_identity" not in saved_config:
            install.fail(
                "Existing config predates setup. Use deploy with that config."
            )
        saved = saved_config["setup_identity"] if saved_config else {}
        if not saved and vm_state.is_file():
            marker = install.read_json(vm_state)
            if marker.get("target") == "vm":
                saved = marker
        settings = saved_config or saved
        if args.video_retention is None:
            args.video_retention = settings.get(
                "video_retention" if saved_config else "retention"
            )
            if args.video_retention is not None:
                config["video_retention"] = args.video_retention
        select(
            args, endpoint, {**saved, "endpoint": settings.get("endpoint", {})}
        )
        build = select_build(args, saved)
        if args.target == "vm":
            endpoint["host"] = "localhost"
        for field in ("image_inventory", "image_bundle", "registry_auth"):
            if path := getattr(args, field):
                setattr(args, field, path.expanduser().resolve())
        if saved_config:
            config["endpoint"] = {**saved_config["endpoint"]}
        config["endpoint"].update(endpoint)
        config["architecture"] = "amd64"
        if args.image_inventory:
            install.apply_customer_inventory(
                config, install.read_json(args.image_inventory)
            )
        elif args.image_bundle and not build:
            with tarfile.open(args.image_bundle, "r:") as bundle:
                bundle_config(config, bundle)
        architecture = (
            args.platform or "linux/" + config["architecture"]
        ).split("/")[1]
        if architecture != config["architecture"] and not build:
            install.fail(
                "The requested platform differs from the image inventory."
            )
        if architecture != "amd64" and args.target == "host":
            install.fail("Dedicated hosts require linux/amd64 images.")
        if args.target == "host":
            if (
                platform.system() != "Linux"
                or platform.machine() != "x86_64"
                or (
                    platform.freedesktop_os_release().get("ID"),
                    platform.freedesktop_os_release().get("VERSION_ID"),
                )
                != ("ubuntu", "24.04")
            ):
                install.fail(
                    "Dedicated-host setup requires Ubuntu 24.04 amd64."
                )
        elif args.target == "vm":
            directory = args.vm_dir.expanduser().resolve()
            vm.check_setup_directory(
                directory, args.https_port, args.ssh_port, architecture
            )
        if (
            (
                args.target == "host"
                or (args.target == GUEST and args.image_bundle)
            )
            and os.geteuid() != 0
            and not shutil.which("sudo")
        ):
            install.fail("Local K3s setup requires sudo.")
        if build:
            if os.geteuid() == 0 and os.environ.get("SUDO_USER"):
                install.fail(
                    "Run setup as your regular user with access to Docker."
                )
            if not shutil.which("docker"):
                install.fail(
                    "Install and start Docker with Buildx to build images."
                )
            subprocess.run(
                ["docker", "info", "--format", "{{.OSType}}"], check=True
            )
            subprocess.run(["docker", "buildx", "version"], check=True)
        if not (args.image_bundle or args.registry_auth):
            pull_secret = settings.get(
                "image_pull_secret" if saved_config else "pull_secret"
            )
            if saved_config and pull_secret:
                config["image_pull_secret"] = pull_secret
        auth = registry_auth(
            args,
            config,
            args.images == "published"
            and inventory.get("publication_mode")
            in ("private-rehearsal", "private-staging"),
            auth_file,
        )
        if auth:
            config["image_pull_secret"] = PULL_SECRET
        identity = {
            "target": args.target,
            "images": args.images,
            "context": args.context,
            "inventory": str(args.image_inventory)
            if args.image_inventory
            else None,
            "bundle": str(args.image_bundle) if args.image_bundle else None,
        }
        if args.target == "vm":
            identity.update(
                vm_dir=str(args.vm_dir.expanduser().resolve()),
                port=args.https_port,
                ssh_port=args.ssh_port,
                release=config["release"],
                retention=args.video_retention,
                pull_secret=config.get("image_pull_secret"),
            )
            if architecture != "amd64":
                identity["vm_architecture"] = architecture
        if saved and any(
            saved.get(key) != value for key, value in identity.items()
        ):
            install.fail(
                "The route or artifacts differ from the saved installation."
            )
        if saved_config:
            if any(
                saved_config.get(key) != config.get(key)
                for key in (
                    "release",
                    "images",
                    "architecture",
                    "preloaded_images",
                )
            ):
                install.fail(
                    "Image references differ from the saved installation."
                )
            if any(
                saved_config.get(key) != config.get(key)
                for key in ("endpoint", "video_retention", "image_pull_secret")
            ):
                install.fail(
                    "Use the endpoint and settings from the saved config."
                )
            config = saved_config
        camera_input, _ = cameras.files(args.config)
        saved_cameras = (
            install.read_json(camera_input) if camera_input.is_file() else None
        )
        if args.cameras:
            live = cameras.resolve(
                cameras.read_input(args.cameras.expanduser().resolve()),
                saved_cameras or [],
            )
        elif saved_cameras is not None:
            live = cameras.resolve(saved_cameras, saved_cameras)
        elif saved_config and saved_config["cameras"]:
            live = None  # Cameras configured by hand stay as they are.
        elif args.non_interactive:
            live = []
        else:
            live = cameras.resolve(cameras.prompt(), [])
        if live is not None:
            config["cameras"] = [cameras.settings(camera) for camera in live]
            config.pop("camera_snapshot_ca_file", None)
            config.pop("camera_ca_file", None)
            if any(camera["certificate"] != "public" for camera in live):
                config["camera_ca_file"] = str(
                    args.config.with_name(args.config.name + ".camera-ca.pem")
                )
        if args.target != "host":
            install.validate(config)
        if args.target == "vm":
            _, _, raw_gib, cache_gib = resources.video_storage(config)
            video_gib = raw_gib + cache_gib
            if video_gib > VM_VIDEO_GIB:
                install.fail(
                    f"{len(config['cameras'])} cameras need {video_gib}"
                    " GiB of video storage, but the managed VM holds"
                    f" {VM_VIDEO_GIB} GiB. Use --video-retention 20m, or one"
                    " camera with 24 hours of video."
                )
        dashboard = f"https://{install.authority(endpoint['host'])}"
        if args.https_port is not None:
            dashboard += f":{args.https_port}"
        print(
            f"Destination: {args.target}"
            + (f" ({args.context})" if args.context else "")
            + f"\nImages: {args.images}\nPlatform: linux/{architecture}"
            f"\nDashboard: {dashboard}/"
            + "\nCameras: "
            + (
                ", ".join(
                    camera.get("name", f"Camera {index}")
                    for index, camera in enumerate(config["cameras"], start=1)
                )
                or "none"
            ),
            flush=True,
        )
        if (
            not args.non_interactive
            and ask(None, "Proceed", "yes", choices=("yes", "no")) == "no"
        ):
            return
        statuses = {}
        args.live_cameras, args.camera_ca = live, None
        if live is not None:
            install.replace_private_config(camera_input, live)
            args.camera_ca, statuses = cameras.prepare(
                live, args.config, interactive=not args.non_interactive
            )
            if saved_config and args.target != "vm":
                install.replace_private_config(args.config, config)
        if args.target == "host":
            if config.get("prepared_namespace"):
                install.fail(
                    "Dedicated-host setup requires its own namespace."
                )
            host_tools(args, config["timezone"])
            install.validate_endpoint_config(config)
        elif args.target == "vm":
            vm.required_tools(
                install=True,
                architecture=architecture,
                guided=True,
                privilege=sudo(args),
            )
        if args.target == "host" or (
            args.target == GUEST and args.image_bundle
        ):
            if privilege := sudo(args):
                probe = (
                    ["true"] if args.target == "host" else ["k3s", "--version"]
                )
                subprocess.run(
                    [*privilege, *probe], check=True, stdout=subprocess.DEVNULL
                )
        if args.target == "vm" and not vm.running(
            args.vm_dir.expanduser().resolve()
        ):
            vm.check_ports(args.ssh_port, args.https_port)
        if build:
            from customer_build import build as build_images

            build_images(
                argparse.Namespace(
                    output=args.image_bundle,
                    registry=None,
                    platform=f"linux/{architecture}",
                    builder=args.builder,
                    postgres_image=None,
                    influxdb_image=None,
                )
            )
            with tarfile.open(args.image_bundle, "r:") as bundle:
                bundle_config(config, bundle)
            install.validate(config)
        if auth and not args.registry_auth:
            install.record_config(auth_file, auth)
        if args.target == "vm":
            install.record_config(vm_state, identity)
            vm_setup(args, inventory, identity, auth)
        else:
            cluster = deploy_setup(args, config, identity, auth)
            # Before a live camera can be configured: the demo writes
            # under the configured camera_id.
            if args.target == "host" and not args.skip_demo:
                install.smoke_demo(cluster)
            if live is not None:
                cameras.summary(live, statuses)
