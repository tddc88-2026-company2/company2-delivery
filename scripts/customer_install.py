#!/usr/bin/env python3
"""Install and operate the customer stack using Python and kubectl."""

import argparse
import base64
from contextlib import contextmanager
from datetime import datetime, timedelta, timezone
import hashlib
from http.client import HTTPSConnection, HTTPException
import platform
import ipaddress
import ssl
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import shlex
import subprocess
import sys
import tarfile
import time
import tempfile
from urllib.parse import urlencode
from uuid import UUID, uuid4
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

import customer_resources as resources
from customer_vm import K3S_VERSION, readiness

LOCAL_KUBECONFIG = "/etc/rancher/k3s/k3s.yaml"

ROOT = Path(__file__).resolve().parents[1]
SCRIPT_DIR = Path(__file__).resolve().parent
IMAGES = (*resources.APPS, "ingestion", *resources.DATABASES)
PASSWORDS = (
    "POSTGRES_PASSWORD",
    "PART3_DB_PASSWORD",
    "INFLUXDB_INIT_PASSWORD",
    "INFLUXDB_TOKEN",
)
SELECTOR = "app.kubernetes.io/managed-by=analytics-customer-install"
STAGING_MARKER = "analytics-course-staging"
INFLUX_ID_PATTERN = r"[0-9a-f]{16}"


def fail(message):
    raise RuntimeError(message)


def read_json(path):
    try:
        return json.loads(path.read_text())
    except (OSError, ValueError):
        fail(f"Cannot read JSON from {path}; check its existence and format.")


def validate(config):
    required = {
        "endpoint",
        "namespace",
        "release",
        "images",
        "storage_class",
        "storage",
        "timezone",
        "camera_id",
        "cameras",
        "credentials",
    }
    if (
        not isinstance(config, dict)
        or set(config)
        - {
            "architecture",
            "prepared_namespace",
            "course_managed",
            "image_pull_secret",
            "preloaded_images",
            "developer_feed",
            "camera_snapshots",
            "camera_ca_file",
            "camera_snapshot_ca_file",
            "video_retention",
            "setup_identity",
        }
        != required
    ):
        fail(
            "Configuration keys must match "
            "scripts/customer-config.example.json."
        )
    architecture = config.get("architecture", "amd64")
    if architecture not in resources.ARCHITECTURES:
        fail("Choose an architecture of amd64 or arm64.")
    if architecture != "amd64" and config.get("prepared_namespace"):
        fail("Prepared staging requires amd64.")
    if type(config.get("prepared_namespace", False)) is not bool:
        fail("prepared_namespace must be a boolean.")
    if "image_pull_secret" in config and (
        not isinstance(config["image_pull_secret"], str)
        or not re.fullmatch(
            r"[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?", config["image_pull_secret"]
        )
    ):
        fail("image_pull_secret must name an existing registry Secret.")
    if "video_retention" in config:
        profile = config["video_retention"]
        if (
            not isinstance(profile, str)
            or profile not in resources.VIDEO_RETENTION_PROFILES
        ):
            fail("video_retention must be 20m or 24h.")
    endpoint = config["endpoint"]
    if not isinstance(endpoint, dict):
        fail("Specify endpoint settings.")
    if type(config.get("developer_feed", False)) is not bool or (
        config.get("developer_feed")
        and (
            not config.get("prepared_namespace")
            or endpoint.get("login") != "basic"
        )
    ):
        fail(
            "The staging developer feed requires a prepared namespace "
            "and Basic Auth."
        )
    managed = config.get("course_managed", False)
    if type(managed) is not bool or (
        managed and not config.get("prepared_namespace")
    ):
        fail("course_managed requires a prepared namespace.")
    host = endpoint.get("host", "")
    dns = r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?"
    if not isinstance(host, str) or not host or len(host) > 253:
        fail("Supply an endpoint IP address or DNS name.")
    try:
        ipaddress.ip_address(host)
    except ValueError:
        if not all(re.fullmatch(dns, label) for label in host.split(".")):
            fail("Supply an endpoint IP address or DNS name.")
    else:
        if managed:
            fail("Managed staging requires a DNS hostname.")
        if "%" in host:
            fail("Use an endpoint address without a local IPv6 scope.")
    if "https_port" in endpoint and (
        host != "localhost"
        or type(endpoint["https_port"]) is not int
        or not 1024 <= endpoint["https_port"] <= 65535
    ):
        fail("A high HTTPS port is supported for localhost only.")
    for field in (
        ("ingress_class",) if managed else ("ingress_class", "tls_secret")
    ):
        if not isinstance(endpoint.get(field), str) or not re.fullmatch(
            dns, endpoint[field]
        ):
            fail(f"Invalid endpoint {field}.")
    if managed and any(
        endpoint.get(key)
        for key in ("tls_secret", "certificate_file", "key_file")
    ):
        fail("Managed staging requires controller TLS.")
    if endpoint.get("tls_secret") in (
        "database-credentials",
        "camera-credentials",
        "dashboard-login",
    ):
        fail("Use a dedicated TLS Secret name.")
    if config.get("prepared_namespace") and endpoint.get("login") != "basic":
        fail("Prepared staging requires basic login.")
    if endpoint.get("login") not in ("disabled", "basic"):
        fail("Set endpoint login to disabled or basic.")
    if endpoint["login"] == "basic" and not endpoint.get("htpasswd_file"):
        fail("Supply an htpasswd file for basic login.")
    if bool(endpoint.get("certificate_file")) != bool(
        endpoint.get("key_file")
    ):
        fail("Supply both certificate_file and key_file.")
    namespace = config["namespace"]
    if (
        not isinstance(namespace, str)
        or len(namespace) > 63
        or not re.fullmatch(r"[a-z][a-z0-9]*(?:-[a-z0-9]+)*", namespace)
        or namespace
        in {"default", "kube-system", "kube-public", "kube-node-lease"}
    ):
        fail(
            "Use a dedicated non-system namespace, "
            "for example analytics-system."
        )
    release = config["release"]
    if (
        not isinstance(release, dict)
        or not isinstance(release.get("tag"), str)
        or not re.fullmatch(
            r"[A-Za-z0-9][A-Za-z0-9._+-]*", release.get("tag", "")
        )
        or not re.fullmatch(r"[0-9a-f]{40}", str(release.get("commit", "")))
    ):
        fail(
            "Set release.tag and release.commit (the full 40-character "
            "SHA) from the release inventory."
        )
    if not isinstance(config["images"], dict) or set(config["images"]) != set(
        IMAGES
    ):
        fail(
            "Supply images for part1, part2, part3, frontend, video-service,"
            " ingestion, postgres and influxdb."
        )
    for name, image in config["images"].items():
        if not isinstance(image, str) or re.search(r"\s|[<>]", image):
            fail(
                f"Replace the {name} image placeholder "
                "with its release image reference."
            )
        digest = re.fullmatch(r"[^\s@]+@sha256:[0-9a-f]{64}", image)
        tag = image.rsplit("/", 1)[-1].rsplit(":", 1)
        if not digest and (
            "@" in image
            or len(tag) != 2
            or not re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}", tag[-1])
            or tag[-1] in {"latest", "main", "master", "stable"}
        ):
            fail(
                f"Image {name} requires an explicit release tag "
                "or sha256 digest."
            )
    if type(config.get("preloaded_images", False)) is not bool:
        fail("preloaded_images must be a boolean.")
    if config.get("preloaded_images") and (
        config.get("prepared_namespace")
        or any(
            not re.fullmatch(
                re.escape(f"{resources.LOCAL_IMAGES}/{name}")
                + r"@sha256:[a-f0-9]{64}",
                config["images"][name],
            )
            for name in IMAGES
            if name not in resources.DATABASES
        )
    ):
        fail("Preloaded images must use the digests from the local bundle.")
    if not isinstance(config["credentials"], dict) or set(
        config["credentials"]
    ) != set(PASSWORDS):
        fail(
            "Credentials must contain the four keys in the example "
            "configuration."
        )
    for key, value in config["credentials"].items():
        if not isinstance(value, str) or not re.fullmatch(
            r"[A-Za-z0-9_-]{24,}", value
        ):
            fail(
                f"{key} needs at least 24 URL-safe letters, digits, "
                "underscores or hyphens; use init."
            )
    if not isinstance(config["storage_class"], str):
        fail(
            "storage_class must be a string; empty selects the cluster "
            "default."
        )
    if not isinstance(config["storage"], dict) or set(
        config["storage"]
    ) != set(resources.DATABASES):
        fail("Specify storage for postgres and influxdb.")
    for value in config["storage"].values():
        if not isinstance(value, str) or not re.fullmatch(
            r"[1-9][0-9]*(?:Gi|Ti)", value
        ):
            fail(
                "Storage requests must be positive whole Gi or Ti quantities."
            )
    try:
        if not isinstance(config["camera_id"], str) or not isinstance(
            config["timezone"], str
        ):
            raise ValueError
        UUID(config["camera_id"])
        ZoneInfo(config["timezone"])
    except (ValueError, TypeError, ZoneInfoNotFoundError):
        fail(
            "camera_id must be a UUID and timezone an installed IANA timezone."
        )
    if type(config.get("camera_snapshots", True)) is not bool:
        fail("camera_snapshots must be a boolean.")
    for key in ("camera_ca_file", "camera_snapshot_ca_file"):
        if not isinstance(config.get(key, ""), str):
            fail(f"{key} must be a PEM file path.")
    validate_cameras(config["cameras"], config["camera_id"])


def validate_cameras(cameras, fallback_id):
    """Check camera settings; fallback_id is the ID of an older single
    camera entry without its own camera_id."""
    if not isinstance(cameras, list):
        fail("cameras must be a list.")
    required = {
        "host",
        "username",
        "password",
        "verify_tls",
        "channel_id",
        "topic",
    }
    names, ids = set(), set()
    for index, camera in enumerate(cameras, start=1):
        if (
            not isinstance(camera, dict)
            or not required <= set(camera)
            or set(camera) - required - {"name", "camera_id", "rtsp_url"}
        ):
            fail(
                "Each camera needs host, username, password, verify_tls,"
                " channel_id and topic, and may set name, camera_id and"
                " rtsp_url."
            )
        if any(
            not isinstance(camera[key], str) or not camera[key]
            for key in ("host", "username", "password", "topic")
        ):
            fail(
                "Camera host, username, password and topic must be "
                "nonempty strings."
            )
        if (
            type(camera["verify_tls"]) is not bool
            or type(camera["channel_id"]) is not int
            or camera["channel_id"] < 1
        ):
            fail(
                "Camera verify_tls must be boolean and channel_id a "
                "positive integer."
            )
        host = camera["host"]
        try:
            ipaddress.ip_address(host)
        except ValueError:
            if len(host) > 253 or not all(
                re.fullmatch(
                    r"[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?", label
                )
                for label in host.split(".")
            ):
                fail(f"Camera host {host} must be an IP address or DNS name.")
        name = camera.get("name", f"Camera {index}")
        if not isinstance(name, str) or not name.strip() or name in names:
            fail("Camera names must be distinct nonempty strings.")
        names.add(name)
        rtsp = camera.get("rtsp_url", "rtsp://")
        if not isinstance(rtsp, str) or not rtsp.startswith(
            ("rtsp://", "rtsps://")
        ):
            fail(f"{name}: rtsp_url must start with rtsp:// or rtsps://.")
        camera_id = camera.get("camera_id", fallback_id)
        if camera_id is None or (
            len(cameras) > 1 and "camera_id" not in camera
        ):
            fail("Give each camera its own camera_id when there are several.")
        try:
            camera_id = str(UUID(camera_id))
        except (ValueError, TypeError, AttributeError):
            fail(f"{name}: camera_id must be a UUID.")
        if camera_id in ids:
            fail("Camera camera_id values must be distinct.")
        ids.add(camera_id)


class Cluster:
    def __init__(
        self,
        config,
        context,
        timeout,
        request_timeout=120,
        *,
        kubectl=("kubectl",),
    ):
        self.kubectl = kubectl
        if kubectl == ("kubectl",) and not shutil.which("kubectl"):
            fail("Install kubectl and configure trusted cluster access first.")
        self.config = config
        self.timeout = timeout
        self.request_timeout = request_timeout
        self.namespace = config["namespace"]
        if not context:
            result = subprocess.run(
                [*self.kubectl, "config", "current-context"],
                capture_output=True,
                text=True,
                timeout=20,
                check=False,
            )
            if result.returncode or not result.stdout.strip():
                fail(
                    "No Kubernetes context configured; supply --context "
                    "or configure kubectl."
                )
            context = result.stdout.strip()
        self.context = context

    def run(
        self, *args, manifest=None, sensitive=False, allowed_failure=False
    ):
        command = [
            *self.kubectl,
            "--context",
            self.context,
            "--namespace",
            self.namespace,
            f"--request-timeout={self.request_timeout}s",
            *args,
        ]
        result = subprocess.run(
            command,
            input=manifest,
            text=True,
            capture_output=True,
            timeout=max(self.timeout, self.request_timeout) + 30,
            check=False,
        )
        if result.returncode and not allowed_failure:
            detail = (
                "Details suppressed because this operation contains "
                "credentials."
                if sensitive
                else result.stderr.strip()
            )
            fail(f"kubectl {' '.join(args[:2])} failed: {detail}")
        return result

    def apply(self, *items, sensitive=False, dry_run=False):
        self.run(
            "apply",
            "--server-side",
            "--field-manager=analytics-customer-install",
            *(["--dry-run=server"] if dry_run else []),
            "-f",
            "-",
            # List validation falls back to OpenAPI v2 on older kubectl.
            manifest="\n---\n".join(json.dumps(item) for item in items),
            sensitive=sensitive,
        )

    def owned_namespace(self, *, allow_missing=False):
        result = self.run(
            "get",
            "namespace",
            self.namespace,
            "--ignore-not-found",
            "-o",
            "json",
        )
        if result.stdout.strip():
            current = json.loads(result.stdout)
            if current["metadata"].get("deletionTimestamp"):
                fail(
                    "Namespace is terminating; wait for its deletion "
                    "before reinstalling."
                )
            if self.config.get("course_managed"):
                marker = json.loads(
                    self.run(
                        "get", "configmap", STAGING_MARKER, "-o", "json"
                    ).stdout
                )
                claims = {
                    name: json.loads(
                        self.run(
                            "get",
                            "pvc",
                            resources.database_claim(self.config, name),
                            "-o",
                            "json",
                        ).stdout
                    )
                    for name in resources.DATABASES
                }
                expected = {
                    "namespace_uid": current["metadata"]["uid"],
                    **{
                        claim["metadata"]["name"]: claim["metadata"]["uid"]
                        for claim in claims.values()
                    },
                }
                if (
                    marker.get("immutable") is not True
                    or marker["metadata"].get("deletionTimestamp")
                    or marker.get("data") != expected
                ):
                    fail(
                        "Managed staging opt-in does not match live resources."
                    )
                for name, claim in claims.items():
                    self.check_prepared_claim(name, claim)
                return True
            if any(
                current["metadata"].get("labels", {}).get(k) != v
                for k, v in resources.LABEL.items()
            ):
                fail(
                    "Namespace exists without customer-install "
                    "ownership; select a new dedicated namespace."
                )
        elif not allow_missing or self.config.get("prepared_namespace"):
            fail("Customer namespace does not exist; deploy first.")
        return bool(result.stdout.strip())

    def check_prepared_claim(self, name, claim):
        spec = claim["spec"]
        storage_class = spec.get("storageClassName")
        if self.config.get("course_managed") and storage_class is None:
            storage_class = ""
        if (
            not resources.LABEL.items()
            <= claim["metadata"].get("labels", {}).items()
            or claim["metadata"].get("deletionTimestamp")
            or claim.get("status", {}).get("phase") != "Bound"
            or "ReadWriteOnce" not in spec["accessModes"]
            or spec["resources"]["requests"]["storage"]
            != self.config["storage"][name]
            or storage_class != self.config["storage_class"]
        ):
            claim_name = resources.database_claim(self.config, name)
            fail(f"Prepared PVC {claim_name} differs from config.")

    def prerequisites(self):
        print(
            f"Target context: {self.context}; namespace: {self.namespace}",
            flush=True,
        )
        if "architecture" in self.config:
            architecture = self.config["architecture"]
            nodes = json.loads(
                self.run(
                    "get",
                    "nodes",
                    "-l",
                    f"kubernetes.io/os=linux,kubernetes.io/arch={architecture}",
                    "-o",
                    "json",
                ).stdout
            )["items"]
            if not any(
                not node.get("spec", {}).get("unschedulable")
                and any(
                    condition["type"] == "Ready"
                    and condition["status"] == "True"
                    for condition in node["status"]["conditions"]
                )
                for node in nodes
            ):
                fail(f"No Ready, schedulable Linux {architecture} node.")
        if self.config.get("prepared_namespace"):
            self.owned_namespace()
            if not self.config.get("course_managed"):
                for name in resources.DATABASES:
                    claim = json.loads(
                        self.run(
                            "get",
                            "pvc",
                            resources.database_claim(self.config, name),
                            "-o",
                            "json",
                        ).stdout
                    )
                    self.check_prepared_claim(name, claim)
        else:
            classes = json.loads(
                self.run("get", "storageclasses", "-o", "json").stdout
            )["items"]
            storage_class = self.config["storage_class"]
            if storage_class:
                available = any(
                    c["metadata"]["name"] == storage_class for c in classes
                )
            else:
                available = any(
                    c["metadata"]
                    .get("annotations", {})
                    .get("storageclass.kubernetes.io/is-default-class")
                    == "true"
                    for c in classes
                )
            if not available:
                fail(
                    "No requested/default StorageClass found. Configure "
                    "persistent storage before deployment."
                )
        permissions = (
            ("create", "namespaces"),
            ("get", "secrets"),
            ("create", "secrets"),
            ("patch", "secrets"),
            ("create", "configmaps"),
            ("patch", "configmaps"),
            ("create", "services"),
            ("patch", "services"),
            ("create", "deployments.apps"),
            ("patch", "deployments.apps"),
            ("create", "statefulsets.apps"),
            ("patch", "statefulsets.apps"),
            ("create", "jobs.batch"),
            ("delete", "jobs.batch"),
            ("get", "jobs.batch"),
            ("list", "jobs.batch"),
            ("watch", "jobs.batch"),
            ("list", "pods"),
            ("get", "pods", "--subresource=log"),
        ) + tuple(
            (verb, resource)
            for resource in (
                "serviceaccounts",
                "roles.rbac.authorization.k8s.io",
                "rolebindings.rbac.authorization.k8s.io",
            )
            for verb in ("create", "patch")
        )
        if self.config.get("course_managed"):
            # Check camera-free cleanup, rollout waits, and replay logs
            # before replacing any staging resources.
            permissions += (
                ("get", "pods/postgres-0"),
                ("get", "pods/influxdb-0"),
                ("delete", "deployments.apps/ingestion"),
                ("delete", "secrets/camera-credentials"),
                ("delete", "services/ingestion"),
                ("delete", f"configmaps/{resources.CAMERA_CA_CONFIGMAP}"),
                ("get", "configmaps"),
                ("get", "services/ingestion"),
                ("get", "ingresses.networking.k8s.io/frontend"),
                ("get", "deployments.apps"),
                ("list", "deployments.apps"),
                ("watch", "deployments.apps"),
                ("get", "statefulsets.apps"),
                ("list", "statefulsets.apps"),
                ("watch", "statefulsets.apps"),
                ("patch", "jobs.batch"),
                ("watch", "pods"),
            )
            permissions += tuple(
                (verb, resource)
                for resource in (
                    "secrets/camera-credentials",
                    "services/ingestion",
                    f"configmaps/{resources.CAMERA_CA_CONFIGMAP}",
                )
                for verb in ("list", "watch")
            )
        if resources.camera_snapshots_enabled(self.config):
            permissions += (
                ("create", "networkpolicies.networking.k8s.io"),
                ("patch", "networkpolicies.networking.k8s.io"),
            )
        for permission in permissions:
            if permission[1] == "namespaces" and self.config.get(
                "prepared_namespace"
            ):
                continue
            result = self.run(
                "auth", "can-i", *permission, allowed_failure=True
            )
            if result.returncode or result.stdout.strip() != "yes":
                fail(f"Missing Kubernetes permission: {' '.join(permission)}.")

        if self.config.get("prepared_namespace"):
            account, role, _ = resources.influx_reader_identity(self.namespace)
            # RoleBinding admission needs the Role to exist first.
            self.apply(account, role, dry_run=True)

    def wait(self, kind, name):
        print(f"Waiting for {kind}/{name}…", flush=True)
        current = json.loads(self.run("get", kind, name, "-o", "json").stdout)
        if current["spec"].get("replicas", 1) != 1:
            fail(
                f"{kind}/{name} is stopped or has an unsupported replica "
                "count; use start."
            )
        self.run(
            "rollout", "status", f"{kind}/{name}", f"--timeout={self.timeout}s"
        )

    def wait_job(self, name):
        print(f"Waiting for job/{name}…", flush=True)
        deadline = time.monotonic() + self.timeout
        while time.monotonic() < deadline:
            status = json.loads(
                self.run("get", "job", name, "-o", "json").stdout
            ).get("status", {})
            if status.get("succeeded", 0):
                return
            if status.get("failed", 0) or any(
                c.get("type") == "Failed" and c.get("status") == "True"
                for c in status.get("conditions", [])
            ):
                self.fail_job(name, f"Job {name} failed.")
            time.sleep(2)
        self.fail_job(name, f"Timed out waiting for job/{name}.")

    def fail_job(self, name, message):
        try:
            result = self.run(
                "get",
                "pods",
                "-l",
                f"job-name={name}",
                "--no-headers",
                allowed_failure=True,
            )
        except (OSError, subprocess.TimeoutExpired):
            fail(message)
        if result.returncode == 0 and result.stdout.strip():
            status = result.stdout.strip()
            message += f"\nJob pods:\n{status}"
            if {"ErrImagePull", "ImagePullBackOff"}.intersection(
                status.split()
            ):
                message += (
                    "\nCheck the job image reference and registry access."
                )
        fail(message)

    def replace_job(self, item):
        name = item["metadata"]["name"]
        self.run(
            "delete",
            "job",
            name,
            "--ignore-not-found",
            "--wait=true",
            f"--timeout={self.timeout}s",
        )
        self.apply(item)
        self.wait_job(name)

    @contextmanager
    def temporary_job(self, item):
        name = f"{item['metadata']['name']}-{secrets.token_hex(6)}"
        item["metadata"]["name"] = name
        item["spec"]["ttlSecondsAfterFinished"] = 600
        item["spec"]["activeDeadlineSeconds"] = min(self.timeout, 600)
        try:
            self.run("create", "-f", "-", manifest=json.dumps(item))
            try:
                self.wait_job(name)
            except RuntimeError:
                try:
                    logs = self.run(
                        "logs",
                        f"job/{name}",
                        "--tail=10",
                        allowed_failure=True,
                        sensitive=True,
                    )
                    if logs.stdout.strip():
                        print(logs.stdout.strip(), file=sys.stderr)
                except (OSError, subprocess.TimeoutExpired):
                    pass
                raise
            yield name
        finally:
            failed = sys.exc_info()[0] is not None
            try:
                self.run(
                    "delete",
                    "job",
                    name,
                    "--ignore-not-found",
                    "--cascade=foreground",
                    "--wait=true",
                    f"--timeout={self.timeout}s",
                )
            except (RuntimeError, OSError, subprocess.TimeoutExpired):
                if not failed:
                    raise
                print(
                    f"Warning: could not remove job/{name}.", file=sys.stderr
                )

    def diagnostics(self):
        # Do not dump Secret objects, environment values or application
        # logs.
        for kind in ("pods", "pvc", "deployments", "statefulsets", "jobs"):
            try:
                result = self.run("get", kind, allowed_failure=True)
                print(result.stdout or result.stderr, file=sys.stderr)
            except (OSError, subprocess.TimeoutExpired):
                pass
        print(
            "Inspect failing pod logs with "
            f"kubectl --context {shlex.quote(self.context)} "
            f"-n {self.namespace} logs POD",
            file=sys.stderr,
        )


def authority(host):
    return f"[{host}]" if ":" in host else host


def endpoint_authority(endpoint):
    host = authority(endpoint["host"])
    return (
        f"{host}:{endpoint['https_port']}"
        if "https_port" in endpoint
        else host
    )


def access(cluster):
    print(
        f"Dashboard: https://{endpoint_authority(cluster.config['endpoint'])}/"
    )


def validate_endpoint_certificate(cert, key, host):
    if b"PRIVATE KEY" in cert:
        fail("The certificate chain file contains private key material.")
    with tempfile.TemporaryDirectory() as folder:
        pem = Path(folder) / "chain.pem"
        private = Path(folder) / "key.pem"
        pem.write_bytes(cert)
        private.write_bytes(key)
        ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER).load_cert_chain(
            pem, private, password=b""
        )
        identity = ssl._ssl._test_decode_cert(str(pem))
        now = time.time()
        if (
            not ssl.cert_time_to_seconds(identity["notBefore"])
            <= now
            < ssl.cert_time_to_seconds(identity["notAfter"])
        ):
            fail("Endpoint certificate is outside its validity period.")
        try:
            ip = ipaddress.ip_address(host)
        except ValueError:
            matches = any(
                kind == "DNS"
                and (
                    value.lower() == host
                    or (
                        value.startswith("*.")
                        and "." in host
                        and value[2:].lower() == host.split(".", 1)[1]
                    )
                )
                for kind, value in identity.get("subjectAltName", ())
            )
        else:
            matches = any(
                kind == "IP Address" and ipaddress.ip_address(value) == ip
                for kind, value in identity.get("subjectAltName", ())
            )
        if not matches:
            fail(
                "Endpoint certificate SAN does not match the configured host."
            )


def certificate_resources(cluster, endpoint, host):
    name = endpoint["tls_secret"]
    supplied = bool(endpoint.get("certificate_file"))
    if supplied:
        cert = Path(endpoint["certificate_file"]).read_bytes()
        key = Path(endpoint["key_file"]).read_bytes()
    else:
        existing = cluster.run(
            "get", "secret", name, "-o", "json", sensitive=True
        )
        secret = json.loads(existing.stdout)
        if secret.get("type") != "kubernetes.io/tls":
            fail(
                "Prepared certificate Secret must have type kubernetes.io/tls."
            )
        data = secret["data"]
        cert = base64.b64decode(data["tls.crt"], validate=True)
        key = base64.b64decode(data["tls.key"], validate=True)
    validate_endpoint_certificate(cert, key, host)
    if supplied:
        return [
            resources.resource(
                "Secret",
                name,
                type="kubernetes.io/tls",
                data={
                    "tls.crt": base64.b64encode(cert).decode(),
                    "tls.key": base64.b64encode(key).decode(),
                },
            )
        ]
    return []


def endpoint_resources(cluster):
    endpoint = cluster.config["endpoint"]
    host = endpoint["host"]
    name = endpoint.get("tls_secret")
    secrets_to_apply = (
        []
        if cluster.config.get("course_managed")
        else (certificate_resources(cluster, endpoint, host))
    )
    nginx = (
        (SCRIPT_DIR / "customer-nginx.conf")
        .read_text()
        .replace("ENDPOINT_HOST", endpoint_authority(endpoint))
    )
    auth = ""
    if endpoint["login"] == "basic":
        users = Path(endpoint["htpasswd_file"]).read_bytes()
        secrets_to_apply.append(
            resources.resource(
                "Secret",
                "dashboard-login",
                data={"users": base64.b64encode(users).decode()},
            )
        )
        auth = (
            'auth_basic "Dashboard"; '
            "auth_basic_user_file /customer-auth/users;"
        )
    rule = {
        "http": {
            "paths": [
                {
                    "path": "/",
                    "pathType": "Prefix",
                    "backend": {
                        "service": {"name": "frontend", "port": {"number": 80}}
                    },
                }
            ]
        }
    }
    tls = {"secretName": name} if name else {}
    try:
        ipaddress.ip_address(host)
    except ValueError:
        rule["host"] = host
        tls["hosts"] = [host]
    ingress = resources.resource(
        "Ingress",
        "frontend",
        {
            "ingressClassName": endpoint["ingress_class"],
            "rules": [rule],
            "tls": [tls],
        },
    )
    ingress["apiVersion"] = "networking.k8s.io/v1"
    if cluster.config.get("course_managed"):
        ingress["metadata"]["annotations"] = {
            "nginx.ingress.kubernetes.io/ssl-redirect": "true",
        }
    if cluster.config.get("developer_feed"):
        anchor = "    location /api/ {"
        if nginx.count(anchor) != 1:
            fail("Cannot locate the nginx API route for the developer feed.")
        nginx = nginx.replace(
            anchor,
            """    location /developer/ {
        proxy_pass http://developer-receiver:8090;
        proxy_set_header Authorization "";
        proxy_set_header Host $host;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
        proxy_request_buffering off;
    }
    location = /developer { try_files /index.html =404; }
    location /api/ {""",
        )
    return nginx.replace("ENDPOINT_AUTH", auth), secrets_to_apply, ingress


def baseline_mode(cluster, enabled):
    # Apply the full owned Deployment to preserve field ownership.
    deployment = next(
        item
        for item in resources.processing(cluster.config)
        if item["kind"] == "Deployment" and item["metadata"]["name"] == "part2"
    )
    variables = deployment["spec"]["template"]["spec"]["containers"][0]["env"]
    next(v for v in variables if v["name"] == "DEMO_BASELINE_STUBS")[
        "value"
    ] = str(enabled).lower()
    if enabled:
        # The replay is dated just before now. Outside Part 2's default
        # operating hours its dwell tracks would be after-hours
        # loitering. Only while the demo baselines are on: the hours
        # are part of the after-hours baselines' metric name
        # (integration_images.py).
        variables.append({"name": "OPERATING_HOURS", "value": "00:00-23:59"})
    cluster.apply(deployment)


def migrate_baseline_owner(cluster):
    result = cluster.run(
        "get",
        "deployment",
        "part2",
        "--ignore-not-found",
        "--show-managed-fields=true",
        "-o",
        "json",
    )
    if not result.stdout.strip():
        return
    fields = (
        json.loads(result.stdout).get("metadata", {}).get("managedFields", [])
    )
    if any(
        field.get("manager") == "analytics-customer-install"
        and field.get("operation") == "Update"
        and "DEMO_BASELINE_STUBS" in json.dumps(field.get("fieldsV1", {}))
        for field in fields
    ):
        # Relinquish the old replay flag; missing means normal mode.
        # Leave other field ownership and credentials alone.
        cluster.run(
            "set",
            "env",
            "deployment/part2",
            "DEMO_BASELINE_STUBS-",
            "--field-manager=analytics-customer-install",
        )


def check_dashboard_access(config, port=443):
    endpoint = config["endpoint"]
    headers = (
        {"Host": endpoint_authority(endpoint)}
        if "https_port" in endpoint
        else {}
    )
    if endpoint["login"] == "basic":
        credentials = os.environ.get("CUSTOMER_DASHBOARD_BASIC_AUTH")
        if config.get("course_managed") and not credentials:
            password = os.environ.get("K8S_STAGING_AUTH_PASSWORD")
            if password:
                credentials = f"company2:{password}"
        if not credentials:
            fail(
                "Set CUSTOMER_DASHBOARD_BASIC_AUTH for dashboard verification."
            )
        encoded = base64.b64encode(credentials.encode()).decode()
        headers["Authorization"] = f"Basic {encoded}"
    conn = None
    try:
        context = ssl.create_default_context()
        if certificate_file := endpoint.get("certificate_file"):
            try:
                context.load_verify_locations(cafile=certificate_file)
            except (OSError, ValueError):
                fail("Cannot load certificate_file as a PEM certificate.")
        conn = HTTPSConnection(
            endpoint["host"], port, timeout=15, context=context
        )
        conn.request("GET", "/api/health", headers=headers)
        response = conn.getresponse()
        if response.status != 200:
            fail(f"Dashboard health returned HTTP {response.status}.")
        payload = json.loads(response.read(4096))
        if not isinstance(payload, dict) or (
            payload.get("service"),
            payload.get("status"),
        ) != ("part3", "ok"):
            fail("Dashboard health did not report a healthy Part 3 service.")
    except ssl.SSLCertVerificationError as exc:
        # OpenSSL codes for expiration and endpoint name mismatch.
        code = getattr(exc, "verify_code", None)
        if code == 10:
            fail("Dashboard TLS certificate has expired. Renew it.")
        if code in (62, 64):
            fail("Dashboard TLS certificate does not match endpoint.host.")
        fail(
            "Dashboard TLS verification failed. "
            "Trust its CA or set SSL_CERT_FILE."
        )
    except (OSError, HTTPException):
        fail("Could not reach the dashboard API over HTTPS.")
    except ValueError:
        fail("Dashboard health returned an invalid response.")
    finally:
        if conn is not None:
            conn.close()


def reconcile_influx_reader(cluster, script):
    cluster.apply(*resources.influx_reader_identity(cluster.namespace))
    name = resources.INFLUX_READER_SECRET
    if not cluster.run(
        "get", "secret", name, "--ignore-not-found", "-o", "name"
    ).stdout.strip():
        cluster.run(
            "create",
            "-f",
            "-",
            manifest=json.dumps(
                resources.resource("Secret", name, type="Opaque")
            ),
        )
    with cluster.temporary_job(
        resources.influx_reader_job(cluster.config, script, "")
    ) as job_name:
        encoded_id = cluster.run(
            "get",
            "secret",
            name,
            "-o",
            f"jsonpath={{.data.{resources.INFLUX_READER_ID}}}",
            sensitive=True,
        ).stdout.strip()
        try:
            reader_id = base64.b64decode(encoded_id, validate=True).decode()
        except ValueError:
            fail("Invalid InfluxDB reader authorization ID.")
        if not re.fullmatch(INFLUX_ID_PATTERN, reader_id):
            fail("Invalid InfluxDB reader authorization ID.")
        try:
            status = cluster.run(
                "logs", f"job/{job_name}", sensitive=True, allowed_failure=True
            )
            report = status.stdout.strip() if status.returncode == 0 else ""
        except (OSError, subprocess.TimeoutExpired):
            report = ""
        if report not in ("cleanup-needed", "reader-current"):
            print(
                "Warning: skipped stale InfluxDB reader cleanup. "
                "The reader Job did not report stale authorization status.",
                file=sys.stderr,
            )
        return reader_id, report == "cleanup-needed"


def database_secret(cluster, namespace_exists):
    expected = resources.credentials(cluster.config)
    if namespace_exists:
        current = cluster.run(
            "get",
            "secret",
            "database-credentials",
            "--ignore-not-found",
            "-o",
            "json",
            sensitive=True,
        ).stdout
        if current.strip():
            if json.loads(current).get("data") != expected:
                fail(
                    "Database credentials differ from the existing "
                    "installation. Restore the original config; "
                    "automatic rotation is unsupported."
                )
            return None
        if cluster.config.get("prepared_namespace"):
            fail("Prepared claims require the database-credentials Secret.")
        claims = json.loads(cluster.run("get", "pvc", "-o", "json").stdout)[
            "items"
        ]
        if claims:
            fail(
                "Persistent volumes exist but database credentials are "
                "missing. Restore the original Secret before deployment."
            )
    return resources.resource(
        "Secret", "database-credentials", type="Opaque", data=expected
    )


def deploy(
    cluster, *, setup_config=None, registry_auth=None, load_bundle=None
):
    config = cluster.config
    guided = setup_config is not None
    cluster.prerequisites()
    if guided:
        cluster.run("get", "ingressclass", config["endpoint"]["ingress_class"])
    namespace_exists = cluster.owned_namespace(allow_missing=True)
    # Read all packaged files before changing the cluster.
    nginx, endpoint_secrets, ingress = endpoint_resources(cluster)
    setup = (SCRIPT_DIR / "part3-db-setup.sh").read_text()
    reader_script = (SCRIPT_DIR / "course_influx_reader.py").read_text()
    direct_snapshots = resources.camera_snapshots_enabled(config)
    ca_pem = None
    # The CA verifies every camera connection, not only snapshots.
    if config["cameras"] and resources.camera_ca_file(config):
        try:
            ca_pem = Path(resources.camera_ca_file(config)).read_text()
            if re.search(r"-----BEGIN [^-]*PRIVATE KEY-----", ca_pem):
                fail(
                    "The camera CA file must contain public CA "
                    "certificates only."
                )
            ssl.create_default_context().load_verify_locations(cadata=ca_pem)
        except (OSError, ValueError) as exc:
            fail(f"Cannot load the camera CA file: {exc}")
    ip_endpoint = "host" not in ingress["spec"]["rules"][0]
    dedicated_ip = ip_endpoint and getattr(cluster, "bootstrap", False)
    prepared_ingress = config.get("prepared_namespace") or (
        ip_endpoint and not dedicated_ip
    )
    if prepared_ingress or (guided and namespace_exists):
        current = cluster.run(
            "get", "ingress", "frontend", "--ignore-not-found", "-o", "json"
        ).stdout
        if prepared_ingress and not current:
            fail("Use a DNS hostname or supply a prepared frontend ingress.")
        if current:
            existing = json.loads(current)
            labels = existing["metadata"].get("labels", {})
            if (
                any(
                    existing["spec"].get(k) != v
                    for k, v in ingress["spec"].items()
                )
                or (
                    (guided or config.get("prepared_namespace"))
                    and not resources.LABEL.items() <= labels.items()
                )
                or (
                    config.get("course_managed")
                    and not ingress["metadata"]["annotations"].items()
                    <= existing["metadata"].get("annotations", {}).items()
                )
            ):
                kind = "Prepared" if prepared_ingress else "Existing"
                fail(f"{kind} frontend ingress differs from config.")
    db_secret = database_secret(cluster, namespace_exists)
    registry_secret = None
    existing_registry_secret = ""
    if guided and (name := config.get("image_pull_secret")):
        existing_registry_secret = (
            cluster.run(
                "get",
                "secret",
                name,
                "--ignore-not-found",
                "-o",
                "json",
                sensitive=True,
            ).stdout
            if namespace_exists
            else ""
        )
        if existing_registry_secret:
            existing = json.loads(existing_registry_secret)
            if existing.get("type") != "kubernetes.io/dockerconfigjson" or (
                registry_auth
                and not resources.LABEL.items()
                <= existing["metadata"].get("labels", {}).items()
            ):
                fail(
                    "Use a dedicated pull Secret of type "
                    "kubernetes.io/dockerconfigjson."
                )
        elif not registry_auth:
            fail("Create the prepared registry pull Secret before setup.")
        if registry_auth:
            registry_secret = resources.resource(
                "Secret",
                name,
                type="kubernetes.io/dockerconfigjson",
                data={
                    ".dockerconfigjson": base64.b64encode(
                        json.dumps(registry_auth).encode()
                    ).decode()
                },
            )
    ai_revision = None
    if config.get("course_managed"):
        ai_revision = (
            cluster.run(
                "get",
                "secret",
                resources.PART3_AI_SECRET,
                "--ignore-not-found",
                "-o",
                "jsonpath={.metadata.resourceVersion}",
                sensitive=True,
            ).stdout.strip()
            or None
        )
    if load_bundle is not None:
        load_bundle()
    if guided:
        record_config(setup_config, config)
    if not namespace_exists:
        cluster.run(
            "create",
            "-f",
            "-",
            manifest=json.dumps(
                resources.resource("Namespace", cluster.namespace)
            ),
        )
    if db_secret:
        cluster.run(
            "create", "-f", "-", manifest=json.dumps(db_secret), sensitive=True
        )
    if registry_secret:
        if existing_registry_secret:
            cluster.apply(registry_secret, sensitive=True)
        else:
            cluster.run(
                "create",
                "-f",
                "-",
                manifest=json.dumps(registry_secret),
                sensitive=True,
            )
    cluster.apply(
        resources.resource(
            "ConfigMap", "customer-nginx", data={"default.conf": nginx}
        ),
        resources.resource(
            "ConfigMap", "part3-db-setup", data={"part3-db-setup.sh": setup}
        ),
    )
    cluster.apply(*resources.databases(config))
    for name in resources.DATABASES:
        cluster.wait("statefulset", name)
    reader_id, stale_readers = reconcile_influx_reader(cluster, reader_script)
    migrate_baseline_owner(cluster)
    cluster.apply(*resources.processing(config))
    for name in ("part1", "part2", "video-service"):
        cluster.wait("deployment", name)
    if config.get("developer_feed"):
        cluster.wait("deployment", "developer-receiver")
    cluster.replace_job(resources.setup_job(config))
    if endpoint_secrets:
        cluster.apply(*endpoint_secrets, sensitive=True)
    cluster.apply(
        *resources.dashboard(
            config, nginx, influx_reader_id=reader_id, ai_revision=ai_revision
        )
    )
    for name in ("part3", "frontend"):
        cluster.wait("deployment", name)
    if dedicated_ip:
        store = resources.resource(
            "TLSStore",
            "default",
            {
                "defaultCertificate": {
                    "secretName": config["endpoint"]["tls_secret"]
                }
            },
        )
        store["apiVersion"] = "traefik.io/v1alpha1"
        cluster.apply(store)
    if not prepared_ingress:
        cluster.apply(ingress)
    if config["cameras"]:
        cluster.apply(
            resources.resource(
                "Secret",
                "camera-credentials",
                type="Opaque",
                data={
                    "CAMERAS_JSON": base64.b64encode(
                        json.dumps(
                            [
                                {
                                    **camera,
                                    "camera_id": camera.get(
                                        "camera_id", config["camera_id"]
                                    ),
                                }
                                for camera in config["cameras"]
                            ]
                        ).encode()
                    ).decode(),
                },
            ),
            sensitive=True,
        )
        if ca_pem is not None:
            cluster.apply(
                resources.resource(
                    "ConfigMap",
                    resources.CAMERA_CA_CONFIGMAP,
                    data={"ca.pem": ca_pem},
                )
            )
        if direct_snapshots:
            cluster.apply(
                resources.snapshot_network_policy(),
                resources.service("ingestion", resources.SNAPSHOT_PORT),
            )
        cluster.apply(resources.ingestion(config))
        # Updating a Secret does not restart existing containers.
        cluster.run("rollout", "restart", "deployment/ingestion")
        cluster.wait("deployment", "ingestion")
        names = ", ".join(
            camera.get("name", f"Camera {index}")
            for index, camera in enumerate(config["cameras"], start=1)
        )
        print(
            f"Camera pod started for {names}; this does not verify camera "
            "connectivity or metadata delivery."
        )
    else:
        cluster.run(
            "delete",
            "deployment",
            "ingestion",
            "--ignore-not-found",
            "--wait=true",
            f"--timeout={cluster.timeout}s",
        )
        cluster.run(
            "delete", "secret", "camera-credentials", "--ignore-not-found"
        )
    if not direct_snapshots:
        cluster.run("delete", "service", "ingestion", "--ignore-not-found")
    if ca_pem is None:
        cluster.run(
            "delete",
            "configmap",
            resources.CAMERA_CA_CONFIGMAP,
            "--ignore-not-found",
        )
    print(
        f"Release {config['release']['tag']} "
        f"({config['release']['commit']}) workloads are ready."
    )
    print(
        "Readiness is not end-to-end acceptance. On a fresh install the "
        "dashboard may be empty."
    )
    access(cluster)
    if not stale_readers:
        return
    try:
        check_dashboard_access(config)
    except RuntimeError as exc:
        print(
            f"Warning: deferred stale InfluxDB reader cleanup. {exc}",
            file=sys.stderr,
        )
        return
    try:
        with cluster.temporary_job(
            resources.influx_reader_job(config, reader_script, reader_id)
        ):
            pass
    except (RuntimeError, OSError, subprocess.TimeoutExpired):
        print(
            "Warning: could not run stale InfluxDB reader cleanup. "
            "Check the reader Job error. The next deploy will retry.",
            file=sys.stderr,
        )


def export_replay_report(cluster, fixture, run_id):
    logs = cluster.run("logs", "job/demo-replay", "--container=replay").stdout
    prefix = "DEMO_REPLAY_REPORT="
    lines = [
        line.removeprefix(prefix)
        for line in logs.splitlines()
        if line.startswith((prefix, "{"))
    ]
    try:
        if len(lines) != 1:
            raise ValueError("Expected one report")
        report = json.loads(lines[0])
        tracks = report["track_ids"]
        if (
            report["run_id"] != run_id
            or report["fixture_sha256"]
            != hashlib.sha256(fixture.encode()).hexdigest()
            or not isinstance(tracks, dict)
            or not tracks
            or any(
                not isinstance(k, str) or not k or v != f"{run_id}-{k}"
                for k, v in tracks.items()
            )
            or type(report["observations_sent"]) is not int
            or report["observations_sent"] < 1
            or not isinstance(report["original_start"], str)
            or not isinstance(report["replay_start"], str)
        ):
            raise ValueError("Invalid report")
        for key in ("original_start", "replay_start"):
            if (
                datetime.fromisoformat(
                    report[key].replace("Z", "+00:00")
                ).tzinfo
                is None
            ):
                raise ValueError("Report timestamps require timezones")
    except (ValueError, KeyError, TypeError):
        fail(
            "Replay report missing or invalid; inspect the completed Job "
            "and verify the ingestion image matches this installer."
        )
    with tempfile.NamedTemporaryFile(
        mode="w",
        prefix="replay-report-",
        suffix=".json",
        dir=".",
        delete=False,
    ) as output:
        json.dump(report, output, indent=2)
        output.write("\n")
    print(f"Replay report saved to {output.name}", flush=True)
    return report


def completed_replay_cycle(logs, track_ids):
    completed = set()
    groups = {}
    for line in logs.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            continue
        if not isinstance(event, dict) or not event.get("cycle_id"):
            continue
        cycle = event["cycle_id"]
        if event.get("msg") == "processing_cycle_completed":
            completed.add(cycle)
        elif (
            event.get("msg") == "processing_group"
            and event.get("rule") == "fast_movement"
        ):
            groups.setdefault(cycle, set()).update(
                track["track_id"] for track in event["tracks"]
            )
    return next(
        (
            cycle
            for cycle, tracks in groups.items()
            if cycle in completed and track_ids <= tracks
        ),
        None,
    )


def part2_pods(cluster):
    return json.loads(
        cluster.run(
            "get", "pods", "-l", f"{SELECTOR},app=part2", "-o", "json"
        ).stdout
    )["items"]


def verify_staging_replay(cluster, report, old_uids):
    expected = read_json(ROOT / "demo/expectations.json")
    evaluated = {
        report["track_ids"][track["id"]]
        for track in expected["tracks"]
        if track.get("baselines") is not False
        and any(
            event["event_type"] == "velocity_of_object"
            for event in track["events"]
        )
    }
    if not evaluated:
        fail("The staging replay has no expected evaluation receipts.")
    deadline = time.monotonic() + 180
    while True:
        replacements = [
            pod["metadata"]
            for pod in part2_pods(cluster)
            if pod["metadata"]["uid"] not in old_uids
            and not pod["metadata"].get("deletionTimestamp")
            and pod["status"].get("phase") == "Running"
        ]
        cycle = None
        if len(replacements) == 1:
            logs = cluster.run(
                "logs", "pod/" + replacements[0]["name"], allowed_failure=True
            )
            if logs.returncode == 0:
                cycle = completed_replay_cycle(logs.stdout, evaluated)
        if cycle:
            proof = {
                "run_id": report["run_id"],
                "cycle_id": cycle,
                "tracks": sorted(evaluated),
            }
            path = Path(f"processing-receipt-{report['run_id']}.json")
            path.write_text(json.dumps(proof, indent=2) + "\n")
            print(f"Processing receipt saved to {path}", flush=True)
            return
        if time.monotonic() >= deadline:
            fail("No completed Part 2 cycle covered the staging replay.")
        time.sleep(2)


def send_zones_to_part1(cluster):
    """Restart Part 3, which sends all zones to Part 1 when it starts,
    and wait until Part 1 has replaced its zones."""
    since = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())
    cluster.run("rollout", "restart", "deployment/part3")
    cluster.wait("deployment", "part3")
    for _ in range(30):
        log = cluster.run(
            "logs", "deployment/part1", f"--since-time={since}"
        ).stdout
        if '"zone config replaced"' in log:
            return
        time.sleep(2)
    fail("Part 1 did not get the demo zone; inspect the part1 logs.")


def demo_ready(cluster):
    """Fail unless a demo replay may run: no live camera, all
    applications ready and Part 2 in normal mode. Changes nothing."""
    cluster.owned_namespace()
    if cluster.config["cameras"]:
        fail("Disable live cameras before replaying synthetic demo data.")
    running_camera = cluster.run(
        "get", "deployment", "ingestion", "--ignore-not-found", "-o", "name"
    )
    if running_camera.stdout.strip():
        fail(
            "Live ingestion is deployed. Deploy the camera-free "
            "configuration before replay."
        )
    for name in resources.APPS:
        cluster.wait("deployment", name)
    state = json.loads(
        cluster.run("get", "deployment", "part2", "-o", "json").stdout
    )
    variables = state["spec"]["template"]["spec"]["containers"][0].get(
        "env", []
    )
    mode = next(
        (
            v.get("value")
            for v in variables
            if v["name"] == "DEMO_BASELINE_STUBS"
        ),
        None,
    )
    if mode != "false":
        fail(
            "Part 2 must start in normal mode "
            "(DEMO_BASELINE_STUBS=false). Run deploy to restore it "
            "first."
        )


def demo(cluster, run_id=None, check=None, ready=False):
    """Replay the camera-free demo and return its report. check, if
    given, is called with the report while the demo baselines are still
    on, in place of the short wait for Part 2. ready skips demo_ready
    when the caller has run it.
    """
    if not ready:
        demo_ready(cluster)
    fixture = (ROOT / "demo" / "metadata.json").read_text()
    zone_files = {
        "demo-camera.sql": (SCRIPT_DIR / "demo-camera.sql").read_text(),
        "demo_zone.py": (SCRIPT_DIR / "demo_zone.py").read_text(),
        "expectations.json": (ROOT / "demo" / "expectations.json").read_text(),
    }
    cluster.apply(
        resources.resource(
            "ConfigMap", "demo-metadata", data={"metadata.json": fixture}
        ),
        resources.resource("ConfigMap", "demo-zone", data=zone_files),
    )
    # Part 2 measures dwell only inside zones: the camera gets
    # the demo zone before the replay. An installed demo zone is reused.
    cluster.replace_job(resources.demo_camera_job(cluster.config))
    cluster.replace_job(resources.demo_zone_job(cluster.config))
    # Every replay, also a retry that finds the zone already saved,
    # confirms that Part 1 has the zones: an earlier try may have saved
    # the zone and failed before Part 1 got it.
    send_zones_to_part1(cluster)
    print(
        "Appending synthetic demo data with temporary demo-stub-v1 "
        "baselines; no database reset."
    )
    replay_finished = False
    primary_error = None
    try:
        baseline_mode(cluster, True)
        cluster.wait("deployment", "part2")
        run_id = run_id or str(uuid4())
        cluster.replace_job(resources.replay_job(cluster.config, run_id))
        replay_finished = True
        report = export_replay_report(cluster, fixture, run_id)
        managed = cluster.config.get("course_managed")
        old_uids = (
            {pod["metadata"]["uid"] for pod in part2_pods(cluster)}
            if managed
            else set()
        )
        cluster.run("rollout", "restart", "deployment/part2")
        cluster.wait("deployment", "part2")
        if managed:
            # Read receipts before the demo-baseline pod stops.
            verify_staging_replay(cluster, report, old_uids)
        elif check:
            check(report)
        else:
            print(
                "Replay completed. Waiting 5 seconds for Part 2 processing. "
                "Check the stored results after replay.",
                flush=True,
            )
            time.sleep(5)
    except BaseException as error:
        primary_error = error
        raise
    finally:
        print("Restoring DEMO_BASELINE_STUBS=false…", flush=True)
        cleanup_errors = []
        if not replay_finished:
            try:
                cluster.run(
                    "delete",
                    "job",
                    "demo-replay",
                    "--ignore-not-found",
                    "--wait=true",
                    f"--timeout={cluster.timeout}s",
                )
            except BaseException as error:
                cleanup_errors.append(type(error).__name__)
        try:
            baseline_mode(cluster, False)
            cluster.wait("deployment", "part2")
        except BaseException as error:
            cleanup_errors.append(type(error).__name__)
        if cleanup_errors:
            message = (
                "Replay cleanup incomplete ("
                + ", ".join(cleanup_errors)
                + "). Run deploy with the original configuration to restore "
                "normal mode; inspect job/workload status before retrying."
            )
            if primary_error is not None:
                print(
                    message + " Original replay error preserved.",
                    file=sys.stderr,
                )
            else:
                fail(message)
    if check:
        return report
    print(
        "Refresh the dashboard and inspect results. Synthetic records "
        "remain stored."
    )
    access(cluster)
    return report


def demo_anomalies(cluster, report, output=Path("replay-check")):
    """Compare the replay's anomalies with demo/expectations.json, as
    validate_demo.py does, in a Job that reads them from Part 3 until
    they match twice in a row or 180 seconds pass. Returns whether they
    matched; the last mismatches are saved in output/mismatches.json.
    """
    query = urlencode(
        {
            "limit": 500,
            "camera_id": cluster.config["camera_id"],
            "start_time": (
                datetime.fromisoformat(
                    report["replay_start"].replace("Z", "+00:00")
                )
                - timedelta(seconds=1)
            ).isoformat(),
        }
    )
    cluster.apply(
        resources.resource(
            "ConfigMap",
            "demo-check",
            data={
                "validate_demo.py": (
                    SCRIPT_DIR / "validate_demo.py"
                ).read_text(),
                "expectations.json": (
                    ROOT / "demo/expectations.json"
                ).read_text(),
                "report.json": json.dumps(report),
            },
        )
    )
    cluster.replace_job(
        resources.demo_check_job(
            cluster.config, "http://part3:8000/anomalies?" + query
        )
    )
    logs = cluster.run("logs", "job/demo-check").stdout
    prefix = "DEMO_CHECK="
    found = [
        line.removeprefix(prefix)
        for line in logs.splitlines()
        if line.startswith(prefix)
    ]
    result = (
        json.loads(found[-1])
        if found
        else {"passed": False, "mismatches": [{"error": logs[-2000:]}]}
    )
    output.mkdir(exist_ok=True)
    (output / "mismatches.json").write_text(json.dumps(result, indent=2))
    if result["passed"]:
        print("Demo check: PASS, the replay's anomalies match.", flush=True)
    else:
        print(
            "Demo check: the replay's anomalies differ from "
            f"demo/expectations.json; see {output / 'mismatches.json'}.",
            flush=True,
        )
    return result["passed"]


# Holds the run ID and time window of a demo check until its data is
# removed (smoke_demo).
DEMO_PENDING = "demo-pending"


def now_margin():
    """Now plus a margin for the database clock, as ISO text."""
    return (datetime.now(timezone.utc) + timedelta(minutes=1)).isoformat()


def remove_demo(cluster, run_id, since, until):
    """Remove what the demo replay run_id stored between `since` and
    `until`: its InfluxDB points and its PostgreSQL rows
    (demo-remove.sql)."""
    expected = read_json(ROOT / "demo/expectations.json")
    camera = cluster.config["camera_id"]
    # Replayed times end when the replay runs and start up to an hour
    # earlier (demo_zone.REPLAY_MARGIN). No camera sends meanwhile.
    start = (since - timedelta(hours=1)).isoformat()
    stop = until.isoformat()
    predicates = [f'camera_id="{camera}" AND event_type="zone_object_count"']
    for track in expected["tracks"]:
        replayed = f"{run_id}-{track['id']}"
        predicates += [
            f'camera_id="{camera}" AND track_id="{replayed}"',
            f'camera_id="{camera}" AND object_track_id="{replayed}"',
        ]
    # InfluxDB first: Part 2 would rebuild deleted rows from its points.
    cluster.replace_job(
        resources.demo_remove_influx_job(
            cluster.config, start, stop, predicates
        )
    )
    cluster.apply(
        resources.resource(
            "ConfigMap",
            "demo-remove",
            data={
                "demo-remove.sql": (SCRIPT_DIR / "demo-remove.sql").read_text()
            },
        )
    )
    cluster.replace_job(
        resources.demo_remove_job(
            cluster.config,
            run_id,
            since.isoformat(),
            stop,
            expected["zones"][0]["name"],
        )
    )
    removed = cluster.run("logs", "job/demo-remove").stdout
    if "removed_zones=0" not in removed.split():
        # Part 1 asks Part 3 for the zones when it starts. Sent now, the
        # smaller version would be ignored.
        cluster.run("rollout", "restart", "deployment/part1")
        cluster.wait("deployment", "part1")


def smoke_demo(cluster):
    """Setup's end-to-end check: replay the camera-free demo, compare
    its anomalies with demo/expectations.json, then remove its data,
    also when the replay or the check fails."""
    if cluster.config["cameras"]:
        print("Camera-free demo skipped: live cameras are configured.")
        return
    # Before anything is written: a refused demo removes nothing.
    demo_ready(cluster)
    pending = cluster.run(
        "get", "configmap", DEMO_PENDING, "--ignore-not-found", "-o", "json"
    ).stdout
    if pending.strip():
        earlier = json.loads(pending)["data"]
        print("Removing the data of an earlier demo check first.", flush=True)
        remove_demo(
            cluster,
            earlier["run_id"],
            datetime.fromisoformat(earlier["since"]),
            datetime.fromisoformat(earlier.get("until") or now_margin()),
        )
        cluster.run("delete", "configmap", DEMO_PENDING)
    print(
        "Checking the installation with the camera-free demo; its data "
        "is removed afterwards.",
        flush=True,
    )
    run_id = str(uuid4())
    # A margin for the database clock.
    since = (datetime.now(timezone.utc) - timedelta(minutes=1)).isoformat()
    # Saved first, so a later check removes this run if this one cannot.
    record = {"run_id": run_id, "since": since}
    cluster.apply(resources.resource("ConfigMap", DEMO_PENDING, data=record))
    result = {}
    problems = []
    try:
        demo(
            cluster,
            run_id,
            lambda report: result.update(
                passed=demo_anomalies(cluster, report)
            ),
            ready=True,
        )
    except Exception as error:
        problems.append(f"The demo replay failed: {error}")
    finally:
        try:
            record["until"] = now_margin()
            cluster.apply(
                resources.resource("ConfigMap", DEMO_PENDING, data=record)
            )
            remove_demo(
                cluster,
                run_id,
                datetime.fromisoformat(since),
                datetime.fromisoformat(record["until"]),
            )
            cluster.run("delete", "configmap", DEMO_PENDING)
            print("Demo data removed.", flush=True)
        except Exception as error:
            problems.append(
                f"Removing the demo data failed: {error} The next setup "
                "or replay --smoke-test removes it first."
            )
    if result.get("passed") is False:
        problems.append("The demo's anomalies did not match.")
    if problems:
        fail(
            " ".join(problems)
            + " The installation is deployed and usable; Part 2 is back in"
            " normal mode unless stated above."
        )


def inventory_images(inventory, name):
    try:
        release = {
            "tag": inventory["version"],
            "commit": inventory["source_commit"],
        }
        images = {
            name: entry["reference"]
            for name, entry in inventory["images"].items()
        }
        return release, images, inventory.get("platform")
    except (AttributeError, KeyError, TypeError):
        fail(f"Invalid {name}; check the image inventory.")


def apply_customer_inventory(config, inventory, name="customer-images.json"):
    release, images, platform = inventory_images(inventory, name)
    if release != config["release"]:
        fail("Image inventory must match the release tag and source commit.")
    if platform not in tuple(
        f"linux/{arch}" for arch in resources.ARCHITECTURES
    ):
        fail("Image inventory platform must be linux/amd64 or linux/arm64.")
    if not all(
        isinstance(value, str)
        and re.fullmatch(r"[^\s@]+@sha256:[a-f0-9]{64}", value)
        for value in images.values()
    ):
        fail("Specify an exact digest for each image in the inventory.")
    config.update(images=images, architecture=platform.split("/")[1])


def bundle_inventory(bundle):
    applications = set(IMAGES) - set(resources.DATABASES)
    members = bundle.getmembers()
    inventory_name = "customer-images.json"
    if (
        len(members) != len(applications) + 1
        or {member.name for member in members}
        != {inventory_name, *(f"{name}.tar" for name in applications)}
        or any(not member.isfile() or not member.size for member in members)
        or bundle.getmember(inventory_name).size > 64 * 1024
    ):
        fail("Invalid image bundle; rebuild it with customer_build.py.")
    with bundle.extractfile(inventory_name) as stream:
        return json.load(stream)


def check_bundle_node(cluster, architecture):
    nodes = json.loads(cluster.run("get", "nodes", "-o", "json").stdout)[
        "items"
    ]
    if (
        len(nodes) != 1
        or nodes[0]["metadata"]["labels"].get("kubernetes.io/arch")
        != architecture
    ):
        fail("The bundle requires one K3s node matching its architecture.")


def import_bundle(cluster, bundle, *, k3s=("k3s",)):
    config = cluster.config
    check_bundle_node(cluster, config["architecture"])

    def present(reference):
        result = subprocess.run(
            [*k3s, "crictl", "inspecti", reference],
            capture_output=True,
            timeout=cluster.request_timeout,
        )
        return (
            result.returncode == 0
            and reference in json.loads(result.stdout)["status"]["repoDigests"]
        )

    with tempfile.TemporaryDirectory() as folder:
        archive = Path(folder) / "image.tar"
        for name in sorted(set(IMAGES) - set(resources.DATABASES)):
            reference = config["images"][name]
            if present(reference):
                continue
            print(f"Importing {name} into local K3s…", flush=True)
            with (
                bundle.extractfile(f"{name}.tar") as source,
                archive.open("wb") as target,
            ):
                shutil.copyfileobj(source, target, 1024 * 1024)
            subprocess.run(
                [
                    *k3s,
                    "ctr",
                    "--namespace",
                    "k8s.io",
                    "images",
                    "import",
                    "--local",
                    "--base-name",
                    reference.split("@", 1)[0],
                    "--digests",
                    str(archive),
                ],
                check=True,
                timeout=cluster.timeout,
            )
            if not present(reference):
                fail(f"The local K3s image store is missing {reference}.")


def verify_release(config):
    release, images, _ = inventory_images(
        read_json(ROOT / "release-inventory.json"), "release-inventory.json"
    )
    if config["release"] != release:
        fail("Release tag or commit differs from release-inventory.json.")
    if config["images"] != images:
        fail("Image references differ from release-inventory.json.")
    print(f"Release tag, commit and all {len(images)} image references match.")


def write_private_config(path, config):
    with tempfile.TemporaryDirectory(dir=path.parent) as folder:
        temporary = Path(folder) / path.name
        descriptor = os.open(
            temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600
        )
        with os.fdopen(descriptor, "w") as stream:
            json.dump(config, stream, indent=2)
            stream.write("\n")
        os.link(temporary, path)


def record_config(path, config):
    if not path.exists():
        write_private_config(path, config)
    elif read_json(path) != config:
        fail(f"Settings differ from the saved installation in {path}.")


def validate_endpoint_config(config):
    validate(config)
    endpoint = config["endpoint"]
    if endpoint.get("certificate_file"):
        validate_endpoint_certificate(
            Path(endpoint["certificate_file"]).read_bytes(),
            Path(endpoint["key_file"]).read_bytes(),
            endpoint["host"],
        )


def configure_endpoint(path, config, updates):
    if not isinstance(config, dict) or not isinstance(
        config.get("endpoint"), dict
    ):
        fail("Specify endpoint settings in the existing configuration.")
    endpoint = config["endpoint"]
    endpoint.update(updates)
    validate_endpoint_config(config)
    path = path.resolve()
    replace_private_config(path, config)
    print(f"Updated HTTPS endpoint settings in {path}.")


def replace_private_config(path, config):
    with tempfile.TemporaryDirectory(dir=path.parent) as folder:
        temporary = Path(folder) / path.name
        write_private_config(temporary, config)
        temporary.replace(path)


def new_config(video_retention):
    config = read_json(SCRIPT_DIR / "customer-config.example.json")
    if video_retention is not None:
        config["video_retention"] = video_retention
    # InfluxDB's setup CLI can parse a leading dash as an option.
    config["credentials"] = {
        key: "a" + secrets.token_urlsafe(32) for key in PASSWORDS
    }
    return config


def init_config(path, video_retention=None):
    config = new_config(video_retention)
    write_private_config(path, config)
    release = config.get("release", {})
    published = bool(re.fullmatch(r"[0-9a-f]{40}", release.get("commit", "")))
    guidance = (
        "Run python3 scripts/customer_install.py verify-release to check the "
        "release and image references. "
        if published
        else "Supply the release tag/SHA and exact images "
        "from the release inventory. "
    )
    print(
        f"Created {path} with private credentials. "
        + guidance
        + "Review namespace, storage and camera settings before deployment."
    )


def bootstrap_host(timeout):
    if (
        os.geteuid() != 0
        or platform.system() != "Linux"
        or platform.machine() != "x86_64"
        or platform.freedesktop_os_release().get("ID") != "ubuntu"
        or platform.freedesktop_os_release().get("VERSION_ID") != "24.04"
    ):
        fail("Bootstrap requires root on Ubuntu 24.04 amd64.")
    from customer_setup import locked

    with locked(Path("/run/lock/company2-k3s-install.lock")):
        marker = Path("/etc/rancher/company2-bootstrap-ca")
        ca = Path("/var/lib/rancher/k3s/server/tls/server-ca.crt")
        pending = marker.with_suffix(".pending")
        bootstrapping = not marker.exists()
        if not bootstrapping:
            if (
                marker.read_text()
                != hashlib.sha256(ca.read_bytes()).hexdigest()
            ):
                fail(
                    "Existing cluster identity differs from installer record."
                )
        else:
            bootstrap_config = marker.with_suffix(".yaml")

            def missing_unit(service):
                result = subprocess.run(
                    [
                        "systemctl",
                        "show",
                        "-p",
                        "LoadState",
                        "--value",
                        service,
                    ],
                    capture_output=True,
                    text=True,
                )
                return result.stdout.strip() == "not-found"

            if shutil.which("kubelet") or Path("/etc/kubernetes").exists():
                fail("Bootstrap requires a fresh or installer-owned host.")
            if not all(
                missing_unit(service) for service in ("kubelet", "k3s-agent")
            ):
                fail("Bootstrap requires a fresh or installer-owned host.")
            cluster_files = (
                Path("/etc/rancher/k3s").exists()
                or Path("/var/lib/rancher/k3s").exists()
            )
            if not missing_unit("k3s"):
                unit = subprocess.run(
                    ["systemctl", "cat", "k3s"],
                    capture_output=True,
                    text=True,
                    check=True,
                ).stdout
                if not pending.is_file() or str(bootstrap_config) not in unit:
                    fail("Bootstrap requires a fresh or installer-owned host.")
            elif cluster_files or (
                shutil.which("k3s")
                and not (pending.is_file() and bootstrap_config.is_file())
            ):
                fail("Bootstrap requires a fresh or installer-owned host.")
            pending.parent.mkdir(exist_ok=True)
            pending.touch(mode=0o600, exist_ok=True)
            if not bootstrap_config.exists():
                bootstrap_config.write_text("{}\n")
            with tempfile.TemporaryDirectory() as folder:
                script = Path(folder) / "install.sh"
                subprocess.run(
                    [
                        "curl",
                        "--fail",
                        "--location",
                        "--silent",
                        "--show-error",
                        "https://get.k3s.io",
                        "-o",
                        script,
                    ],
                    check=True,
                )
                subprocess.run(
                    [
                        "sh",
                        script,
                        "server",
                        "--config",
                        str(bootstrap_config),
                    ],
                    check=True,
                    env={
                        **{
                            key: value
                            for key, value in os.environ.items()
                            if not key.startswith(("INSTALL_K3S_", "K3S_"))
                        },
                        "INSTALL_K3S_VERSION": K3S_VERSION,
                    },
                )
        version = subprocess.check_output(["k3s", "--version"], text=True)
        if K3S_VERSION not in version.split():
            fail(
                "Installed K3s version differs from the qualification version."
            )
        subprocess.run(["systemctl", "start", "k3s"], check=True)
        if bootstrapping:
            pending.write_text(hashlib.sha256(ca.read_bytes()).hexdigest())
            pending.replace(marker)
    os.environ["KUBECONFIG"] = LOCAL_KUBECONFIG
    subprocess.run(
        [
            "bash",
            "-eu",
            "-o",
            "pipefail",
            "-c",
            readiness(timeout, ingress=True),
        ],
        check=True,
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = (
        "setup",
        "bootstrap-host",
        "install",
        "init",
        "verify-release",
        "configure-endpoint",
        "preflight",
        "deploy",
        "start",
        "status",
        "replay",
        "stop",
        "uninstall",
    )
    # Managed VM setup runs vm-guest-setup inside its guest; it is not a
    # customer route, so help leaves it out.
    parser.add_argument(
        "command",
        choices=(*commands, "vm-guest-setup"),
        metavar="{" + ",".join(commands) + "}",
    )
    parser.add_argument(
        "--config", type=Path, default=Path("customer-config.json")
    )
    parser.add_argument(
        "--video-retention",
        choices=resources.VIDEO_RETENTION_PROFILES,
        help="Install/init: video retention profile (customer default: 24h)",
    )
    parser.add_argument(
        "--context",
        help="Kubeconfig context of the installed deployment",
    )
    parser.add_argument(
        "--timeout",
        type=int,
        default=600,
        help="Seconds per rollout/job (default 600)",
    )
    parser.add_argument(
        "--request-timeout",
        type=int,
        default=120,
        help="Seconds per Kubernetes API request (default 120)",
    )
    parser.add_argument(
        "--delete-data",
        action="store_true",
        help="Uninstall: delete the namespace, including database PVCs",
    )
    parser.add_argument(
        "--confirm", help="Uninstall: exact namespace name required"
    )
    parser.add_argument(
        "--smoke-test",
        action="store_true",
        help="Replay: check the results, then remove the demo data",
    )
    parser.add_argument(
        "--bootstrap",
        action="store_true",
        help="Use local K3s (default for install without --context)",
    )
    parser.add_argument(
        "--image-inventory",
        type=Path,
        help="Install: use customer-built images from a registry inventory",
    )
    parser.add_argument(
        "--image-bundle",
        type=Path,
        help="Setup: import a local image bundle built for this release",
    )
    parser.add_argument(
        "--image-pull-secret",
        help="Install: pull images with this prepared registry Secret",
    )
    endpoint_options = {
        "host": "Dashboard DNS name or IP address",
        "ingress_class": "Kubernetes ingress class name",
        "tls_secret": "Kubernetes TLS Secret name",
        "certificate_file": "PEM certificate chain, leaf first",
        "key_file": "Server private key PEM file",
    }
    endpoint_group = parser.add_argument_group(
        "install and configure-endpoint options"
    )
    for name, description in endpoint_options.items():
        endpoint_group.add_argument(
            "--" + name.replace("_", "-"), help=description
        )
    import customer_setup

    customer_setup.add_options(parser)
    args = parser.parse_args()
    endpoint_updates = {
        name: getattr(args, name)
        for name in endpoint_options
        if getattr(args, name) is not None
    }
    bootstrap = args.bootstrap or (
        args.command == "install" and not args.context
    )
    cluster = None
    try:
        if not 1 <= args.request_timeout <= 3600:
            fail("request-timeout must be between 1 and 3600 seconds.")
        if args.timeout < 1 or args.timeout > 3600:
            fail("timeout must be between 1 and 3600 seconds.")
        if (args.delete_data or args.confirm) and args.command != "uninstall":
            fail("--delete-data and --confirm are only valid with uninstall.")
        if args.smoke_test and args.command != "replay":
            fail("--smoke-test is only valid with replay.")
        if args.skip_demo and args.command != "setup":
            fail("--skip-demo is only valid with setup.")
        if args.command in ("setup", "vm-guest-setup"):
            if args.command == "vm-guest-setup":
                if args.target:
                    fail("VM guest setup does not take --target.")
                args.target = customer_setup.GUEST
                args.non_interactive = True
            customer_setup.setup(args, endpoint_updates)
            return 0
        if args.command == "bootstrap-host":
            bootstrap_host(args.timeout)
            return 0
        if args.bootstrap and (
            args.command not in ("install", "deploy") or args.context
        ):
            fail("Use --bootstrap with install or deploy on a dedicated host.")
        if args.video_retention is not None and args.command not in (
            "install",
            "init",
        ):
            fail("Use --video-retention with install or init.")
        if args.command == "configure-endpoint" and not endpoint_updates:
            fail("Supply an endpoint option, such as --host.")
        if endpoint_updates and args.command not in (
            "install",
            "configure-endpoint",
        ):
            fail("Use endpoint options with install or configure-endpoint.")
        if (args.image_inventory or args.image_pull_secret) and (
            args.command != "install" or bootstrap
        ):
            fail("Use image options with install and an existing --context.")
        if args.image_bundle:
            fail("Use --image-bundle with setup --images build.")
        if args.command == "init":
            init_config(args.config, args.video_retention)
            return 0
        if args.command == "install":
            retry = ["python3", "scripts/customer_install.py", "deploy"]
            if bootstrap:
                retry = ["sudo", *retry, "--bootstrap"]
            else:
                retry.extend(["--context", args.context])
            if args.config != Path("customer-config.json"):
                retry.extend(["--config", str(args.config)])
            retry_command = shlex.join(retry)
            if os.path.lexists(args.config):
                fail(
                    "Config already exists. Keep it and retry with "
                    f"{retry_command}"
                )
            if not args.host:
                fail("Install requires --host for the dashboard hostname.")
            if not args.certificate_file and (
                bootstrap or not args.tls_secret
            ):
                fail(
                    "Supply --certificate-file and --key-file, or select an "
                    "existing cluster and name its prepared --tls-secret."
                )
            config = new_config(args.video_retention)
            config["endpoint"].update(endpoint_updates)
            verify_release(config)
            if args.image_inventory:
                apply_customer_inventory(
                    config,
                    read_json(args.image_inventory),
                    args.image_inventory.name,
                )
            if args.image_pull_secret:
                config["image_pull_secret"] = args.image_pull_secret
            validate_endpoint_config(config)
        else:
            config = read_json(args.config)
            if args.command == "configure-endpoint":
                configure_endpoint(args.config, config, endpoint_updates)
                return 0
            validate(config)
            if args.command == "verify-release":
                verify_release(config)
                return 0
        if bootstrap and (
            config.get("prepared_namespace")
            or config.get("architecture", "amd64") != "amd64"
            or config["endpoint"]["ingress_class"] != "traefik"
        ):
            fail("Bootstrap requires dedicated-host Traefik ingress on amd64.")
        if args.command == "install":
            write_private_config(args.config, config)
            print(
                f"Saved private config to {args.config}. "
                f"Keep it and retry with {retry_command} if needed."
            )
        if bootstrap:
            bootstrap_host(args.timeout)
        cluster = Cluster(
            config, args.context, args.timeout, args.request_timeout
        )
        cluster.bootstrap = bootstrap
        if args.command == "preflight":
            if not config.get("course_managed"):
                fail("Preflight requires managed staging.")
            cluster.prerequisites()
            endpoint_resources(cluster)
        elif args.command in ("install", "deploy", "start"):
            deploy(cluster)
        elif args.command == "replay" and args.smoke_test:
            smoke_demo(cluster)
        elif args.command == "replay":
            demo(cluster)
        else:
            cluster.owned_namespace()
            applications = resources.APPS
            if config.get("developer_feed"):
                applications += ("developer-receiver",)
            if args.command == "status":
                cluster.diagnostics()
                for name in resources.DATABASES:
                    cluster.wait("statefulset", name)
                for name in applications:
                    cluster.wait("deployment", name)
                if config["cameras"]:
                    cluster.wait("deployment", "ingestion")
                access(cluster)
            elif args.command == "stop":
                for kind, names in (
                    ("deployment", ("ingestion", *applications)),
                    ("statefulset", resources.DATABASES),
                ):
                    for name in names:
                        existing = cluster.run(
                            "get",
                            kind,
                            name,
                            "--ignore-not-found",
                            "-o",
                            "name",
                        )
                        if existing.stdout.strip():
                            cluster.run(
                                "scale", f"{kind}/{name}", "--replicas=0"
                            )
                    # Completed Job pods remain present; wait only for
                    # this phase's workloads.
                    cluster.run(
                        "wait",
                        "--for=delete",
                        "pod",
                        "-l",
                        f"{SELECTOR},app in ({','.join(names)})",
                        f"--timeout={args.timeout}s",
                    )
                print(
                    "Application stopped. Database volumes and "
                    "credentials retained. Use start to resume."
                )
            elif args.command == "uninstall":
                if args.confirm != cluster.namespace:
                    fail(
                        "Uninstall requires --confirm with the exact "
                        "customer namespace name."
                    )
                if args.delete_data and config.get("prepared_namespace"):
                    fail("Prepared namespace deletion is disabled.")
                if args.delete_data:
                    cluster.run(
                        "delete",
                        "namespace",
                        cluster.namespace,
                        "--wait=true",
                        f"--timeout={args.timeout}s",
                    )
                    print(
                        "Namespace and PVCs deleted. Backend disk "
                        "disposal follows the StorageClass reclaim "
                        "policy."
                    )
                else:
                    cluster.run(
                        "delete",
                        "deployments,statefulsets,services,jobs,configmaps,"
                        "networkpolicies"
                        + (
                            ""
                            if config.get("prepared_namespace")
                            else ",ingresses"
                        ),
                        "-l",
                        SELECTOR,
                        "--wait=true",
                        f"--timeout={args.timeout}s",
                    )
                    print(
                        "Workloads removed. Namespace, database PVCs and"
                        " Secrets retained; keep the original config to "
                        "reinstall."
                    )
        return 0
    except (
        RuntimeError,
        OSError,
        ValueError,
        KeyError,
        TypeError,
        tarfile.TarError,
        subprocess.SubprocessError,
        KeyboardInterrupt,
        EOFError,
    ) as exc:
        message = (
            "Interrupted." if isinstance(exc, KeyboardInterrupt) else str(exc)
        )
        print(f"ERROR: {message}", file=sys.stderr)
        if args.command in (
            "verify-release",
            "configure-endpoint",
            "bootstrap-host",
        ):
            return 1
        if args.command in ("setup", "vm-guest-setup"):
            return 1
        if cluster:
            cluster.diagnostics()
        print(
            "No automatic reset or rollback was performed. After an "
            "interrupted replay, run deploy to restore normal baseline "
            "mode.",
            file=sys.stderr,
        )
        return 1


if __name__ == "__main__":
    sys.exit(main())
