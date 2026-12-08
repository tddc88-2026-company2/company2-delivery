"""Offline behavioural tests; every subprocess call is intercepted."""

from contextlib import redirect_stderr, redirect_stdout
import io
import base64
import hashlib
import json
import os
import runpy
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import Mock, patch
from uuid import uuid4

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import course_influx_reader as reader  # noqa: E402
import customer_install as install  # noqa: E402
import customer_resources as resources  # noqa: E402


def configuration():
    value = json.loads(
        (install.SCRIPT_DIR / "customer-config.example.json").read_text()
    )
    value["release"] = {"tag": "v0.3.0", "commit": "a" * 40}
    value["images"] = {
        name: f"registry.example.test/analytics/{name}:v0.3.0"
        for name in install.IMAGES
    }
    value["credentials"] = {
        key: "fixture_secret_" + "x" * 32 for key in install.PASSWORDS
    }
    return value


def deployment_env(items, name):
    """The env of the Deployment called name in items, as a dict."""
    workload = next(
        item
        for item in items
        if item["kind"] == "Deployment" and item["metadata"]["name"] == name
    )
    return {
        item["name"]: item.get("value")
        for item in workload["spec"]["template"]["spec"]["containers"][0][
            "env"
        ]
    }


class DashboardAccessTests(unittest.TestCase):
    def test_checks_part3_through_authenticated_https(self):
        config = configuration()
        config["endpoint"]["login"] = "basic"
        with (
            patch.dict(
                os.environ, {"CUSTOMER_DASHBOARD_BASIC_AUTH": "user:fixture"}
            ),
            patch.object(install, "HTTPSConnection") as https,
        ):
            response = https.return_value.getresponse.return_value
            response.status = 401
            with self.assertRaisesRegex(
                RuntimeError, "health returned HTTP 401"
            ):
                install.check_dashboard_access(config)
            response.status = 200
            for payload in (
                b'{"service":"part3","status":"degraded"}',
                b'{"service":"other","status":"ok"}',
            ):
                response.read.return_value = payload
                with self.assertRaisesRegex(RuntimeError, "healthy Part 3"):
                    install.check_dashboard_access(config)
            response.read.return_value = b'{"service":"part3","status":"ok"}'
            install.check_dashboard_access(config)
            https.return_value.request.assert_called_with(
                "GET",
                "/api/health",
                headers={"Authorization": "Basic dXNlcjpmaXh0dXJl"},
            )

    def test_reports_missing_basic_auth_and_uses_course_credentials(self):
        config = configuration()
        config["endpoint"]["login"] = "basic"
        with patch.dict(os.environ, {}, clear=True):
            with self.assertRaisesRegex(
                RuntimeError, "CUSTOMER_DASHBOARD_BASIC_AUTH"
            ):
                install.check_dashboard_access(config)
        config["course_managed"] = True
        with (
            patch.dict(
                os.environ,
                {"K8S_STAGING_AUTH_PASSWORD": "fixture"},
                clear=True,
            ),
            patch.object(install, "HTTPSConnection") as https,
        ):
            response = https.return_value.getresponse.return_value
            response.status = 200
            response.read.return_value = b'{"service":"part3","status":"ok"}'
            install.check_dashboard_access(config)
            https.return_value.request.assert_called_with(
                "GET",
                "/api/health",
                headers={"Authorization": "Basic Y29tcGFueTI6Zml4dHVyZQ=="},
            )

    def test_reports_untrusted_private_ca(self):
        config = configuration()
        with patch.object(install, "HTTPSConnection") as https:
            https.return_value.request.side_effect = (
                install.ssl.SSLCertVerificationError("fixture internal detail")
            )
            with self.assertRaisesRegex(
                RuntimeError, "Trust its CA or set SSL_CERT_FILE"
            ):
                install.check_dashboard_access(config)

    def test_reports_dashboard_tls_certificate_errors(self):
        config = configuration()
        for code, message in (
            (10, "certificate has expired"),
            (62, "does not match endpoint.host"),
            (64, "does not match endpoint.host"),
        ):
            with (
                self.subTest(code=code),
                patch.object(install, "HTTPSConnection") as https,
            ):
                error = install.ssl.SSLCertVerificationError()
                error.verify_code = code
                https.return_value.request.side_effect = error
                with self.assertRaisesRegex(RuntimeError, message):
                    install.check_dashboard_access(config)

    def test_reports_invalid_dashboard_certificate_file(self):
        config = configuration()
        with tempfile.TemporaryDirectory() as directory:
            cert = Path(directory) / "dashboard.pem"
            cert.write_text("invalid PEM")
            config["endpoint"]["certificate_file"] = str(cert)
            with self.assertRaisesRegex(
                RuntimeError, "load certificate_file as a PEM certificate"
            ):
                install.check_dashboard_access(config)


class SharedVideoResourcesTest(unittest.TestCase):
    def test_clip_and_staging_feed_use_the_verified_images(self):
        config = configuration()
        config["image_pull_secret"] = "delivery-ghcr"

        def deployments():
            return {
                item["metadata"]["name"]: item["spec"]["template"]["spec"]
                for item in resources.processing(config)
                if item["kind"] == "Deployment"
            }

        customer = deployments()
        self.assertNotIn("developer-receiver", customer)
        self.assertEqual(
            customer["video-service"]["containers"][0]["image"],
            config["images"]["video-service"],
        )
        config["developer_feed"] = True
        staging = deployments()
        self.assertEqual(
            staging.keys() - customer.keys(), {"developer-receiver"}
        )
        receiver = staging["developer-receiver"]
        self.assertEqual(
            receiver["containers"][0]["image"], config["images"]["ingestion"]
        )
        self.assertEqual(
            receiver["imagePullSecrets"], [{"name": "delivery-ghcr"}]
        )

    def test_video_retention_sets_matching_storage(self):
        for staging, selected, expected in (
            (False, None, ("1440", "48Gi", "2Gi", "50Gi", "51Gi")),
            (True, None, ("20", "2Gi", "1Gi", "3Gi", "4Gi")),
            (False, "20m", ("20", "2Gi", "1Gi", "3Gi", "4Gi")),
            (True, "24h", ("1440", "144Gi", "2Gi", "146Gi", "147Gi")),
        ):
            with self.subTest(staging=staging, selected=selected):
                config = configuration()
                config["developer_feed"] = staging
                if selected is not None:
                    config["video_retention"] = selected

                pod = resources.video_service(config)["spec"]["template"][
                    "spec"
                ]
                container = pod["containers"][0]
                variables = {
                    item["name"]: item["value"] for item in container["env"]
                }
                volumes = {
                    item["name"]: item["emptyDir"]["sizeLimit"]
                    for item in pod["volumes"]
                }
                storage = container["resources"]
                self.assertEqual(
                    (
                        variables["RAW_RETENTION_MINUTES"],
                        volumes["raw-video"],
                        volumes["clip-cache"],
                        storage["requests"]["ephemeral-storage"],
                        storage["limits"]["ephemeral-storage"],
                    ),
                    expected,
                )

    def test_zoom_and_focus_are_on_only_for_the_developer_cameras(self):
        """The staging dashboard turns on zoom and focus, as
        k8s/part3.yaml does; a customer install keeps them off."""
        for staging, expected in ((True, "true"), (False, None)):
            with self.subTest(staging=staging):
                config = configuration()
                config["developer_feed"] = staging
                env = deployment_env(resources.dashboard(config, ""), "part3")
                self.assertEqual(env.get("CAMERA_OPTICS_ENABLED"), expected)

    def test_staging_snapshots_use_the_developer_receiver_without_live_cameras(
        self,
    ):
        config = configuration()
        config["developer_feed"] = True
        for enabled in (True, False):
            with self.subTest(enabled=enabled):
                config["camera_snapshots"] = enabled
                receiver_env = deployment_env(
                    resources.processing(config), "developer-receiver"
                )
                backend_env = deployment_env(
                    resources.dashboard(config, ""), "part3"
                )
                camera_ids = receiver_env["DEVELOPER_SNAPSHOT_CAMERAS"].split()
                self.assertEqual(
                    camera_ids,
                    list(resources.DEVELOPER_CAMERAS) if enabled else [],
                )
                self.assertEqual(
                    backend_env.get("CAMERA_SNAPSHOT_UPSTREAM"),
                    "http://developer-receiver:8090" if enabled else None,
                )
                self.assertEqual(
                    backend_env["VIDEO_SERVICE_GRPC_ADDR"],
                    "video-service:50053",
                )
                # Zoom and focus do not depend on snapshots.
                self.assertEqual(
                    backend_env.get("CAMERA_OPTICS_ENABLED"), "true"
                )


class OfflineTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        directory = tempfile.TemporaryDirectory()
        cls.addClassCleanup(directory.cleanup)
        cls.cert = Path(directory.name) / "cert"
        cls.key = Path(directory.name) / "key"
        subprocess.run(
            [
                "openssl",
                "req",
                "-x509",
                "-newkey",
                "rsa:2048",
                "-nodes",
                "-subj",
                "/CN=dashboard.example.org",
                "-addext",
                "subjectAltName=DNS:dashboard.example.org,IP:192.0.2.8,IP:2001:db8::8",
                "-keyout",
                cls.key,
                "-out",
                cls.cert,
            ],
            check=True,
            capture_output=True,
        )

    def setUp(self):
        self.config = configuration()
        self.config["endpoint"].update(
            certificate_file=str(self.cert), key_file=str(self.key)
        )
        self.report_dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.report_dir.cleanup)
        named_file = tempfile.NamedTemporaryFile

        def report_file(**kwargs):
            kwargs["dir"] = self.report_dir.name
            return named_file(**kwargs)

        report_patch = patch.object(
            install.tempfile, "NamedTemporaryFile", side_effect=report_file
        )
        report_patch.start()
        self.addCleanup(report_patch.stop)
        self.enterContext(
            patch.object(install, "uuid4", return_value="prefix")
        )
        self.report = {
            "run_id": "prefix",
            "fixture_sha256": hashlib.sha256(
                (install.ROOT / "demo/metadata.json").read_text().encode()
            ).hexdigest(),
            "track_ids": {"a": "prefix-a"},
            "original_start": "2026-01-01T00:00:00+00:00",
            "replay_start": "2026-11-16T00:00:00+00:00",
            "observations_sent": 2,
        }
        self.report_logs = (
            "An ordinary log line\nDEMO_REPLAY_REPORT="
            + json.dumps(self.report)
            + "\n"
        )
        self.calls = []
        self.items = []
        self.namespace = resources.resource("Namespace", "analytics-system")
        self.existing_credentials = None
        self.reader_secret = None
        self.reader_writes = []
        self.reader_job_reports = {}
        self.ai_revision = None
        self.influx_auths = []
        self.bucket_id = "0000000000000001"
        self.reader_id = "0000000000000002"
        self.pvcs = []
        self.course_marker = None
        self.prepared_ingress = None
        self.camera_running = False
        self.default_storage = True
        self.denied = None
        self.fail_command = None
        self.job_status = {"succeeded": 1}
        self.zone_logs = '{"created_zones": []}'
        self.part1_logs = '{"msg":"zone config replaced","zones":1}'
        self.replicas = 1
        self.mode = "false"
        self.start_patch = patch(
            "customer_install.subprocess.run", side_effect=self.kubectl
        )
        self.runner = self.start_patch.start()
        self.addCleanup(self.start_patch.stop)
        self.which_patch = patch(
            "customer_install.shutil.which", return_value="/fake/kubectl"
        )
        self.which_patch.start()
        self.dashboard_access = self.enterContext(
            patch.object(install, "check_dashboard_access")
        )
        self.addCleanup(self.which_patch.stop)

    def kubectl(self, command, **kwargs):
        default_key = "storageclass.kubernetes.io/is-default-class"
        # This is the only subprocess boundary: no real kubectl is
        # invoked.
        if command == ["kubectl", "config", "current-context"]:
            return subprocess.CompletedProcess(
                command, 0, "fixture-context\n", ""
            )
        self.assertEqual(
            command[:6],
            [
                "kubectl",
                "--context",
                "fixture-context",
                "--namespace",
                "analytics-system",
                "--request-timeout=120s",
            ],
        )
        args = tuple(command[6:])
        documents = [
            json.loads(document)
            for document in (kwargs.get("input") or "").split("\n---\n")
            if document
        ]
        if args[0] == "apply":
            for item in documents:
                self.assertNotEqual(item["kind"], "List")
                if (
                    item.get("kind") == "Deployment"
                    and item["metadata"]["name"] == "part2"
                ):
                    for variable in item["spec"]["template"]["spec"][
                        "containers"
                    ][0]["env"]:
                        if variable["name"] == "DEMO_BASELINE_STUBS":
                            args += (
                                "DEMO_BASELINE_STUBS=" + variable["value"],
                            )
        self.calls.append(args)
        if self.fail_command and self.fail_command(args):
            return subprocess.CompletedProcess(
                command, 1, "", "injected failure"
            )
        result = ""
        if args[:2] == ("get", "namespace"):
            result = json.dumps(self.namespace) if self.namespace else ""
        elif args[:3] == ("get", "configmap", install.STAGING_MARKER):
            if self.course_marker is None:
                return subprocess.CompletedProcess(command, 1, "", "not found")
            result = json.dumps(self.course_marker)
        elif args[:3] == ("get", "ingress", "frontend"):
            result = json.dumps(self.prepared_ingress)
        elif args[:2] == ("get", "storageclasses"):
            result = json.dumps(
                {
                    "items": [
                        {
                            "metadata": {
                                "name": "fixture-storage",
                                "annotations": {
                                    default_key: str(
                                        self.default_storage
                                    ).lower(),
                                },
                            }
                        }
                    ]
                }
            )
        elif args[:2] == ("auth", "can-i"):
            denied = args[2:] == self.denied
            return subprocess.CompletedProcess(
                command, int(denied), "no" if denied else "yes", ""
            )
        elif args[:3] == ("get", "secret", resources.PART3_AI_SECRET):
            self.assertEqual(args[-1], "jsonpath={.metadata.resourceVersion}")
            result = self.ai_revision or ""
        elif args[:3] == ("get", "secret", resources.INFLUX_READER_SECRET):
            if args[-1] == "name":
                result = (
                    f"secret/{resources.INFLUX_READER_SECRET}"
                    if self.reader_secret is not None
                    else ""
                )
            elif args[-1].startswith("jsonpath="):
                result = self.reader_secret.get(resources.INFLUX_READER_ID, "")
            else:
                result = (
                    json.dumps({"data": self.reader_secret})
                    if self.reader_secret
                    else ""
                )
        elif args[:3] == ("get", "secret", "database-credentials"):
            result = (
                json.dumps({"data": self.existing_credentials})
                if self.existing_credentials is not None
                else ""
            )
        elif args[:2] == ("get", "pvc") and args[-1] == "json":
            if args[2] == "-o":
                result = json.dumps({"items": self.pvcs})
            else:
                result = json.dumps(
                    next(
                        pvc
                        for pvc in self.pvcs
                        if pvc["metadata"]["name"] == args[2]
                    )
                )
        elif (
            args[:3] == ("get", "deployment", "ingestion")
            and args[-1] == "name"
        ):
            result = "deployment.apps/ingestion" if self.camera_running else ""
        elif args[0] == "get" and args[1] in ("deployment", "statefulset"):
            result = json.dumps(
                {
                    "spec": {
                        "replicas": self.replicas,
                        "template": {
                            "spec": {
                                "containers": [
                                    {
                                        "env": [
                                            {
                                                "name": "DEMO_BASELINE_STUBS",
                                                "value": self.mode,
                                            }
                                        ]
                                    }
                                ]
                            }
                        },
                    }
                }
            )
        elif args[0] == "logs" and args[1] in self.reader_job_reports:
            result = self.reader_job_reports[args[1]]
        elif args[:2] == ("logs", "job/demo-replay"):
            result = self.report_logs
        elif args[:2] == ("logs", "job/demo-zone"):
            result = self.zone_logs
        elif args[:2] == ("logs", "deployment/part1"):
            result = self.part1_logs
        elif args[:2] == ("get", "job"):
            # The demo zone setup before a replay succeeds; job_status
            # is for the job under test.
            setup = args[2] in ("demo-camera", "demo-zone")
            status = {"succeeded": 1} if setup else self.job_status
            result = json.dumps({"status": status})
        if args[0] in ("apply", "create") and "--dry-run=server" not in args:
            self.items.extend(documents)
            for item in documents:
                if (item["kind"], item["metadata"]["name"]) == (
                    "Secret",
                    resources.INFLUX_READER_SECRET,
                ):
                    self.reader_secret = item.get("data", {})
                if item["kind"] == "Job" and item["metadata"][
                    "name"
                ].startswith(resources.INFLUX_READER_JOB + "-"):
                    command_args = item["spec"]["template"]["spec"][
                        "containers"
                    ][0]["command"]
                    (
                        org,
                        bucket,
                        description,
                        _,
                        id_key,
                        token_key,
                        selected,
                    ) = command_args[3:]
                    stale = reader.reconcile(
                        self.reader_influx,
                        self.reader_kubernetes,
                        org,
                        bucket,
                        description,
                        id_key,
                        token_key,
                        selected,
                        check_reader=lambda token: None,
                    )
                    self.reader_job_reports[
                        f"job/{item['metadata']['name']}"
                    ] = "cleanup-needed" if stale else "reader-current"
        return subprocess.CompletedProcess(command, 0, result, "")

    def reader_influx(self, path, *, method="GET", body=None):
        org_id = "0000000000000000"
        if path == "buckets?org=company2&name=analytics_data":
            return {
                "buckets": [
                    {
                        "id": self.bucket_id,
                        "name": resources.INFLUX_BUCKET,
                        "orgID": org_id,
                    }
                ]
            }
        if path == f"authorizations?orgID={org_id}":
            return {"authorizations": self.influx_auths}
        self.reader_writes.append((method, path))
        if method == "POST" and path == "authorizations":
            auth = {
                **body,
                "id": self.reader_id,
                "token": f"fixture-influx-reader-{self.reader_id}",
                "status": "active",
            }
            self.influx_auths.append(auth)
            return auth
        if method == "DELETE" and path.startswith("authorizations/"):
            self.influx_auths[:] = [
                auth
                for auth in self.influx_auths
                if auth["id"] != path.split("/")[-1]
            ]
            return
        self.fail(f"Unexpected InfluxDB request {method} {path}")

    def reader_kubernetes(self, *, method="GET", body=None):
        if method == "PATCH":
            self.reader_secret.update(body["data"])
        return {
            "metadata": {"resourceVersion": "1"},
            "data": self.reader_secret,
        }

    def cluster(self):
        return install.Cluster(self.config, "fixture-context", 3)

    def cli(self, *arguments):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "config.json"
            path.write_text(json.dumps(self.config))
            output = io.StringIO()
            with (
                patch.object(
                    sys,
                    "argv",
                    [
                        "customer_install.py",
                        *arguments,
                        "--config",
                        str(path),
                        "--context",
                        "fixture-context",
                        "--timeout",
                        "3",
                    ],
                ),
                redirect_stdout(output),
                redirect_stderr(output),
            ):
                code = install.main()
            return code, output.getvalue()

    def mutations(self):
        return [
            call
            for call in self.calls
            if (
                "--dry-run=server" not in call
                and call[0]
                in {
                    "apply",
                    "create",
                    "delete",
                    "scale",
                    "set",
                    "patch",
                }
            )
            or call[:2] == ("rollout", "restart")
        ]


class ConfigurationTests(OfflineTest):
    def test_release_configuration_accepts_tags_and_digests(self):
        install.validate(self.config)
        self.config["images"]["part1"] = (
            "registry.example.test/analytics/part1@sha256:" + "b" * 64
        )
        install.validate(self.config)

    def test_verify_release_checks_identity_and_images_without_kubectl(self):
        inventory = {
            "version": self.config["release"]["tag"],
            "source_commit": self.config["release"]["commit"],
            "images": {
                name: {"reference": reference}
                for name, reference in self.config["images"].items()
            },
        }
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            path = root / "release-inventory.json"
            with patch.object(install, "ROOT", root):
                path.write_text(json.dumps(inventory))
                code, output = self.cli("verify-release")
                self.assertEqual(code, 0)
                self.assertIn("all 8 image references match", output)
                for secret in self.config["credentials"].values():
                    self.assertNotIn(secret, output)
                for key in ("version", "source_commit", "images"):
                    with self.subTest(key=key):
                        mismatch = {
                            **inventory,
                            key: {} if key == "images" else "different",
                        }
                        path.write_text(json.dumps(mismatch))
                        code, output = self.cli("verify-release")
                        self.assertEqual(code, 1)
                        self.assertIn("differ", output)
                path.write_text('{"images": []}')
                code, output = self.cli("verify-release")
                self.assertEqual(code, 1)
                self.assertIn("Invalid release-inventory.json", output)
        self.assertEqual(self.calls, [])

    def test_install_checks_bundle_and_tls_then_bootstraps_or_uses_context(
        self,
    ):
        for context in ([], ["--context", "fixture-context"]):
            with (
                self.subTest(context=context),
                tempfile.TemporaryDirectory() as folder,
            ):
                root = Path(folder)
                path = root / "customer.json"
                inventory = root / "release-inventory.json"
                release = {
                    "version": self.config["release"]["tag"],
                    "source_commit": self.config["release"]["commit"],
                    "images": {
                        name: {"reference": ref}
                        for name, ref in self.config["images"].items()
                    },
                }
                (root / "customer-config.example.json").write_text(
                    json.dumps(self.config)
                )
                args = [
                    "customer_install.py",
                    "install",
                    *context,
                    "--config",
                    str(path),
                    "--host",
                    "192.0.2.8",
                    "--certificate-file",
                    str(self.cert),
                    "--key-file",
                    str(self.key),
                    "--video-retention",
                    "20m",
                ]
                with (
                    patch.object(sys, "argv", args),
                    patch.object(install, "ROOT", root),
                    patch.object(install, "SCRIPT_DIR", root),
                    patch.object(install, "bootstrap_host") as bootstrap,
                    patch.object(install, "Cluster") as cluster,
                    patch.object(install, "deploy") as deploy,
                    redirect_stdout(io.StringIO()),
                    redirect_stderr(io.StringIO()) as errors,
                ):
                    inventory.write_text(
                        json.dumps({**release, "version": "wrong"})
                    )
                    self.assertEqual(install.main(), 1)
                    self.assertFalse(path.exists())
                    cluster.assert_not_called()
                    bootstrap.assert_not_called()

                    inventory.write_text(json.dumps(release))
                    args[args.index("--host") + 1] = "wrong.example.org"
                    self.assertEqual(install.main(), 1)
                    self.assertFalse(path.exists())
                    cluster.assert_not_called()
                    bootstrap.assert_not_called()

                    args[args.index("--host") + 1] = "192.0.2.8"

                    def check_permissions(_cluster):
                        self.assertEqual(
                            stat.S_IMODE(path.stat().st_mode), 0o600
                        )
                        config = json.loads(path.read_text())
                        self.assertEqual(config["video_retention"], "20m")
                        self.assertNotEqual(
                            config["credentials"], self.config["credentials"]
                        )
                        self.assertEqual(_cluster, cluster.return_value)
                        self.assertEqual(cluster.call_args.args[0], config)

                    deploy.side_effect = check_permissions
                    self.assertEqual(install.main(), 0)
                    deploy.assert_called_once_with(cluster.return_value)
                    self.assertIs(cluster.return_value.bootstrap, not context)
                    if context:
                        bootstrap.assert_not_called()
                        self.assertEqual(
                            cluster.call_args.args[1], "fixture-context"
                        )
                    else:
                        bootstrap.assert_called_once_with(600)
                    saved = path.read_bytes()
                    self.assertEqual(install.main(), 1)
                    self.assertEqual(path.read_bytes(), saved)
                    command = "python3 scripts/customer_install.py deploy"
                    retry = (
                        f"{command} --context fixture-context"
                        if context
                        else f"sudo {command} --bootstrap"
                    )
                    self.assertIn(
                        retry + f" --config {path}", errors.getvalue()
                    )
                    deploy.assert_called_once()

    def test_configure_endpoint_updates_only_endpoint_in_private_file(self):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "customer.json"
            path.write_text(json.dumps(self.config))
            args = [
                "customer_install.py",
                "configure-endpoint",
                "--config",
                str(path),
                "--host",
                "192.0.2.8",
                "--ingress-class",
                "custom-ingress",
                "--tls-secret",
                "custom-tls",
                "--certificate-file",
                str(self.cert),
                "--key-file",
                str(self.key),
            ]
            with (
                patch.object(sys, "argv", args),
                redirect_stdout(io.StringIO()),
            ):
                self.assertEqual(install.main(), 0)
            self.assertEqual(
                json.loads(path.read_text()),
                {
                    **self.config,
                    "endpoint": {
                        **self.config["endpoint"],
                        "host": "192.0.2.8",
                        "ingress_class": "custom-ingress",
                        "tls_secret": "custom-tls",
                        "certificate_file": str(self.cert),
                        "key_file": str(self.key),
                    },
                },
            )
            self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)
            saved = path.read_bytes()
            args[args.index("--host") + 1] = "wrong.example.org"
            error = io.StringIO()
            with patch.object(sys, "argv", args), redirect_stderr(error):
                self.assertEqual(install.main(), 1)
            self.assertIn("certificate SAN does not match", error.getvalue())
            self.assertEqual(path.read_bytes(), saved)
        self.assertEqual(self.calls, [])

    def test_placeholder_configuration_fails_without_subprocesses(self):
        self.config = install.read_json(
            install.SCRIPT_DIR / "customer-config.example.json"
        )
        code, _ = self.cli("deploy")
        self.assertEqual(code, 1)
        self.assertEqual(self.calls, [])

    def test_bad_images_fail_before_mutation(self):
        for image in (
            "analytics/part1",
            "analytics/part1:latest",
            "analytics/part1:main",
            "analytics/part1:<version>",
            "analytics/part1@sha256:bad",
        ):
            with self.subTest(image=image):
                self.config["images"]["part1"] = image
                code, _ = self.cli("deploy")
                self.assertEqual(code, 1)
                self.assertEqual(self.mutations(), [])

    def test_system_and_invalid_namespaces_are_rejected(self):
        for namespace in ("default", "kube-system", "../staging", "a" * 64):
            with self.subTest(namespace=namespace):
                self.config["namespace"] = namespace
                with self.assertRaisesRegex(RuntimeError, "namespace"):
                    install.validate(self.config)

    def test_bad_credentials_are_not_echoed(self):
        secret = "do-not-echo-this-password!"
        self.config["credentials"]["POSTGRES_PASSWORD"] = secret
        code, output = self.cli("deploy")
        self.assertEqual(code, 1)
        self.assertNotIn(secret, output)
        self.assertEqual(self.calls, [])

    def test_bad_camera_identity_is_a_clear_validation_error(self):
        for value in (123, [], "invalid"):
            with self.subTest(value=value):
                self.config["camera_id"] = value
                with self.assertRaisesRegex(RuntimeError, "UUID"):
                    install.validate(self.config)

    def test_init_guidance_distinguishes_release_from_source_checkout(self):
        for commit, expected in (
            ("a" * 40, "customer_install.py verify-release"),
            ("<commit>", "Supply the release"),
        ):
            with (
                self.subTest(commit=commit),
                tempfile.TemporaryDirectory() as folder,
            ):
                config = {"release": {"commit": commit}}
                output = io.StringIO()
                with (
                    patch.object(install, "read_json", return_value=config),
                    redirect_stdout(output),
                ):
                    install.init_config(Path(folder) / "config.json")
                self.assertIn(expected, output.getvalue())
                for secret in config["credentials"].values():
                    self.assertNotIn(secret, output.getvalue())

    def test_init_saves_the_selected_video_retention(self):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "customer.json"
            args = [
                "customer_install.py",
                "init",
                "--config",
                str(path),
                "--video-retention",
                "20m",
            ]
            with (
                patch.object(sys, "argv", args),
                redirect_stdout(io.StringIO()),
            ):
                self.assertEqual(install.main(), 0)
            self.assertEqual(
                json.loads(path.read_text())["video_retention"], "20m"
            )
        for invalid in ("1h", 20, [], None):
            with self.subTest(invalid=invalid):
                self.config["video_retention"] = invalid
                with self.assertRaisesRegex(RuntimeError, "video_retention"):
                    install.validate(self.config)

    def test_init_creates_private_file_and_preserves_existing_credentials(
        self,
    ):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "customer.json"
            with redirect_stdout(io.StringIO()):
                install.init_config(path)
            first = path.read_bytes()
            self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)
            generated = json.loads(first)["credentials"]
            self.assertEqual(len(set(generated.values())), 4)
            with self.assertRaises(FileExistsError):
                install.init_config(path)
            self.assertEqual(path.read_bytes(), first)
            self.assertEqual(self.calls, [])


class DeploymentTests(OfflineTest):
    def test_reader_reconciles_on_upgrade_and_redeploy(self):
        self.existing_credentials = resources.credentials(self.config)
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        names = [
            (item["kind"], item["metadata"]["name"]) for item in self.items
        ]
        self.assertLess(
            names.index(("Secret", resources.INFLUX_READER_SECRET)),
            names.index(("Deployment", "part3")),
        )
        self.assertNotIn(("Secret", "database-credentials"), names)
        part3 = self.items[names.index(("Deployment", "part3"))]["spec"][
            "template"
        ]
        variables = {
            var["name"]: var for var in part3["spec"]["containers"][0]["env"]
        }
        self.assertNotIn("INFLUXDB_TOKEN", variables)
        self.assertEqual(
            variables["INFLUXDB_BUCKET"]["value"], resources.INFLUX_BUCKET
        )
        self.assertEqual(
            variables[resources.INFLUX_READER_TOKEN]["valueFrom"][
                "secretKeyRef"
            ]["name"],
            resources.INFLUX_READER_SECRET,
        )
        annotation = "analytics-system/influx-reader-id"
        self.assertEqual(
            part3["metadata"]["annotations"][annotation], self.reader_id
        )

        self.calls.clear()
        self.items.clear()
        self.reader_writes.clear()
        self.assertEqual(self.cli("deploy")[0], 0)
        self.assertEqual(self.reader_writes, [])
        self.assertFalse(any(call[0] == "exec" for call in self.calls))
        self.assertFalse(
            any(
                item["metadata"]["name"] == resources.INFLUX_READER_SECRET
                for item in self.items
            )
        )

        self.influx_auths[0]["status"] = "inactive"
        self.reader_id = "0000000000000003"
        self.items.clear()
        self.assertEqual(self.cli("deploy")[0], 0)
        self.assertEqual(
            [auth["id"] for auth in self.influx_auths], [self.reader_id]
        )
        part3 = next(
            item
            for item in self.items
            if (item["kind"], item["metadata"]["name"])
            == ("Deployment", "part3")
        )
        self.assertEqual(
            part3["spec"]["template"]["metadata"]["annotations"][annotation],
            self.reader_id,
        )

    def test_deleted_reader_is_recreated(self):
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        self.influx_auths.clear()
        self.reader_writes.clear()
        self.reader_id = "0000000000000003"
        self.calls.clear()

        code, output = self.cli("deploy")

        self.assertEqual(code, 0, output)
        self.assertEqual(
            [auth["id"] for auth in self.influx_auths], [self.reader_id]
        )
        self.assertEqual(
            base64.b64decode(
                self.reader_secret[resources.INFLUX_READER_ID]
            ).decode(),
            self.reader_id,
        )
        self.assertEqual(self.reader_writes, [("POST", "authorizations")])

    def test_failed_dashboard_access_defers_stale_reader_cleanup(self):
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        self.influx_auths[0]["status"] = "inactive"
        self.reader_id = "0000000000000003"
        self.config["cameras"] = [
            {
                "host": "camera.example.test",
                "username": "operator",
                "password": "fixture-only",
                "verify_tls": True,
                "channel_id": 1,
                "topic": "com.axis.scene.frame.v1",
            }
        ]
        self.items.clear()
        self.calls.clear()
        self.dashboard_access.side_effect = RuntimeError("injected failure")

        code, output = self.cli("deploy")

        self.assertEqual(code, 0, output)
        self.assertIn(
            "deferred stale InfluxDB reader cleanup. injected failure", output
        )
        names = {
            (item["kind"], item["metadata"]["name"]) for item in self.items
        }
        self.assertIn(("Ingress", "frontend"), names)
        self.assertIn(("Deployment", "ingestion"), names)
        self.assertIn(
            ("rollout", "restart", "deployment/ingestion"), self.calls
        )
        self.assertEqual(len(self.influx_auths), 2)

        self.dashboard_access.side_effect = None
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        self.assertEqual(
            [auth["id"] for auth in self.influx_auths], [self.reader_id]
        )

    def test_fresh_reader_skips_dashboard_check_and_cleanup(self):
        self.dashboard_access.side_effect = RuntimeError("missing credentials")
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        self.dashboard_access.assert_not_called()
        self.assertNotIn("stale InfluxDB reader cleanup", output)

    def test_reader_report_failure_does_not_block_deploy(self):
        self.fail_command = lambda args: (
            args[0] == "logs"
            and args[1].startswith(f"job/{resources.INFLUX_READER_JOB}-")
        )
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        self.assertIn(
            "skipped stale InfluxDB reader cleanup. "
            "The reader Job did not report stale authorization status.",
            output,
        )
        self.assertNotIn("injected failure", output)
        self.dashboard_access.assert_not_called()

    def test_failed_reader_job_blocks_dashboard_rollout(self):
        self.fail_command = lambda args: (
            args[:2] == ("create", "-f")
            and any(item["kind"] == "RoleBinding" for item in self.items)
        )
        code, output = self.cli("deploy")
        self.assertEqual(code, 1)
        self.assertIn("kubectl create", output)
        self.dashboard_access.assert_not_called()
        self.assertFalse(self.reader_secret)

    def test_dashboard_exposes_internal_zone_config_grpc_service(self):
        items = resources.dashboard(self.config, "fixture nginx")
        service = next(
            item
            for item in items
            if item["kind"] == "Service"
            and item["metadata"]["name"] == "part3"
        )
        self.assertEqual(service["spec"]["type"], "ClusterIP")
        self.assertIn(
            {"name": "grpc", "port": 50052, "targetPort": 50052},
            service["spec"]["ports"],
        )

    def test_live_camera_secret_preserves_identity_through_ingestion_loader(
        self,
    ):
        password = "fixture-camera-password-do-not-print"
        self.config["cameras"] = [
            {
                "host": "camera.example.test",
                "username": "operator",
                "password": password,
                "verify_tls": True,
                "channel_id": 1,
                "topic": "com.axis.scene.frame.v1",
            }
        ]
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        self.assertNotIn(password, output)
        self.assertIn("does not verify camera connectivity", output)
        camera_secret = next(
            item
            for item in self.items
            if item["metadata"]["name"] == "camera-credentials"
        )
        self.assertIn("CAMERAS_JSON", camera_secret["data"])
        camera_json = base64.b64decode(
            camera_secret["data"]["CAMERAS_JSON"]
        ).decode()
        loader = runpy.run_path(str(install.ROOT / "ingestion/config.py"))[
            "Config"
        ]
        with patch.dict(os.environ, {"CAMERAS_JSON": camera_json}, clear=True):
            cameras = loader.from_env().cameras
        self.assertEqual(cameras[0].camera_id, self.config["camera_id"])
        self.assertEqual(cameras[0].password, password)
        self.assertTrue(cameras[0].verify_tls)

        ingestion = next(
            item
            for item in self.items
            if item["metadata"]["name"] == "ingestion"
        )
        self.assertNotIn(password, json.dumps(ingestion))

    def test_customer_snapshots_mount_valid_ca_and_route_by_camera_uuid(self):
        self.config["cameras"] = [
            {
                "host": "camera.example.test",
                "username": "operator",
                "password": "fixture-only",
                "verify_tls": True,
                "channel_id": 1,
                "topic": "com.axis.scene.frame.v1",
            }
        ]
        self.config.pop("camera_snapshots")
        self.config["camera_snapshot_ca_file"] = str(self.cert)

        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        items = {
            (item["kind"], item["metadata"]["name"]): item
            for item in self.items
        }
        ca = items["ConfigMap", "camera-snapshot-ca"]
        self.assertEqual(ca["data"]["ca.pem"], self.cert.read_text())
        service = items["Service", "ingestion"]
        self.assertEqual(service["spec"]["ports"][0]["port"], 8090)
        policy = items["NetworkPolicy", "ingestion-snapshots"]
        self.assertEqual(policy["apiVersion"], "networking.k8s.io/v1")
        self.assertEqual(
            policy["spec"]["podSelector"],
            {"matchLabels": {"app": "ingestion"}},
        )
        self.assertEqual(
            policy["spec"]["ingress"],
            [
                {
                    "from": [
                        {
                            "podSelector": {
                                "matchLabels": {
                                    "app": "part3",
                                    **resources.LABEL,
                                }
                            }
                        }
                    ],
                    "ports": [{"protocol": "TCP", "port": 8090}],
                }
            ],
        )
        self.assertLess(self.items.index(policy), self.items.index(service))
        pod = items["Deployment", "ingestion"]["spec"]["template"]["spec"]
        self.assertEqual(
            pod["volumes"][0]["configMap"]["name"], "camera-snapshot-ca"
        )
        ingestion = pod["containers"][0]
        self.assertTrue(ingestion["volumeMounts"][0]["readOnly"])
        env = {item["name"]: item.get("value") for item in ingestion["env"]}
        self.assertEqual(env["ENABLE_VIDEO_STREAM"], "true")
        self.assertEqual(env["CAMERA_CA_CERT"], "/run/camera-ca/ca.pem")
        self.assertEqual(env["CAMERA_SNAPSHOTS_ENABLED"], "true")

        backend = items["Deployment", "part3"]["spec"]["template"]["spec"]
        env = {
            item["name"]: item.get("value")
            for item in backend["containers"][0]["env"]
        }
        self.assertEqual(
            env["CAMERA_SNAPSHOT_UPSTREAM"], "http://ingestion:8090"
        )
        camera = json.loads(env["DASHBOARD_CAMERAS_JSON"])[0]
        self.assertEqual(camera["camera_id"], self.config["camera_id"])

    def test_snapshot_opt_out_disables_ingestion_listener(self):
        self.config["camera_snapshots"] = False
        self.config["cameras"] = [{"verify_tls": True}]
        pod = resources.ingestion(self.config)["spec"]["template"]["spec"]
        container = pod["containers"][0]
        self.assertIn(
            {"name": "CAMERA_SNAPSHOTS_ENABLED", "value": "false"},
            container["env"],
        )
        self.assertNotIn("ports", container)

    def test_camera_free_install_has_no_snapshot_upstream(self):
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        backend = next(
            item
            for item in self.items
            if item["kind"] == "Deployment"
            and item["metadata"]["name"] == "part3"
        )
        env = {
            item["name"]: item.get("value")
            for item in backend["spec"]["template"]["spec"]["containers"][0][
                "env"
            ]
        }
        self.assertEqual(env["CAMERA_SNAPSHOTS_ENABLED"], "false")
        self.assertNotIn("CAMERA_SNAPSHOT_UPSTREAM", env)

    def test_snapshot_ca_bundle_with_private_key_is_not_uploaded(self):
        bundle = Path(self.report_dir.name) / "bundle.pem"
        bundle.write_text(self.cert.read_text() + self.key.read_text())
        self.config["cameras"] = [
            {
                "host": "camera.example.test",
                "username": "operator",
                "password": "fixture-only",
                "verify_tls": True,
                "channel_id": 1,
                "topic": "com.axis.scene.frame.v1",
            }
        ]
        self.config.update(
            camera_snapshots=True, camera_snapshot_ca_file=str(bundle)
        )
        code, output = self.cli("deploy")
        self.assertEqual(code, 1, output)
        self.assertIn("public CA certificates only", output)
        self.assertEqual(self.mutations(), [])

    def test_each_camera_keeps_its_identity_and_the_ca_without_snapshots(self):
        ids = (
            "00000000-0000-0000-0000-0000000000a1",
            "00000000-0000-0000-0000-0000000000a2",
        )
        self.config["cameras"] = [
            {
                "name": name,
                "camera_id": camera_id,
                "host": host,
                "username": "operator",
                "password": "fixture-only",
                "verify_tls": True,
                "channel_id": 1,
                "topic": "com.axis.scene.frame.v1",
            }
            for name, camera_id, host in (
                ("Entrance", ids[0], "192.168.0.90"),
                ("Lobby", ids[1], "lobby.example.test"),
            )
        ]
        self.config.update(
            camera_snapshots=False, camera_ca_file=str(self.cert)
        )
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        self.assertIn("Entrance, Lobby", output)
        items = {
            (item["kind"], item["metadata"]["name"]): item
            for item in self.items
        }
        secret = items["Secret", "camera-credentials"]["data"]["CAMERAS_JSON"]
        sent = json.loads(base64.b64decode(secret))
        self.assertEqual([camera["camera_id"] for camera in sent], list(ids))

        def env(name):
            container = items["Deployment", name]["spec"]["template"]["spec"][
                "containers"
            ][0]
            return {
                item["name"]: item.get("value") for item in container["env"]
            }

        self.assertEqual(env("video-service")["CAMERAS"].split(","), list(ids))
        self.assertEqual(
            json.loads(env("part3")["DASHBOARD_CAMERAS_JSON"]),
            [
                {"id": ids[0], "name": "Entrance", "camera_id": ids[0]},
                {"id": ids[1], "name": "Lobby", "camera_id": ids[1]},
            ],
        )
        # 24 hours of raw video per camera that sends video, no more.
        storage = items["Deployment", "video-service"]["spec"]["template"][
            "spec"
        ]["containers"][0]["resources"]["requests"]["ephemeral-storage"]
        self.assertEqual(storage, "98Gi")
        self.assertEqual(env("part3")["CAMERA_SNAPSHOTS_ENABLED"], "false")
        # Metadata needs the CA too, so it is mounted without snapshots.
        self.assertEqual(
            items["ConfigMap", "camera-snapshot-ca"]["data"]["ca.pem"],
            self.cert.read_text(),
        )
        self.assertEqual(
            env("ingestion")["CAMERA_CA_CERT"], "/run/camera-ca/ca.pem"
        )
        self.assertNotIn(("Service", "ingestion"), items)

    def test_several_cameras_need_distinct_ids_and_valid_hosts(self):
        camera = {
            "host": "192.168.0.90",
            "username": "operator",
            "password": "fixture-only",
            "verify_tls": True,
            "channel_id": 1,
            "topic": "com.axis.scene.frame.v1",
        }
        shared = {"camera_id": self.config["camera_id"]}
        for cameras, message in (
            ([camera, {**camera, "name": "Two"}], "its own camera_id"),
            (
                [{**camera, **shared}, {**camera, **shared, "name": "Two"}],
                "distinct",
            ),
            ([{**camera, "host": "https://camera/"}], "IP address or DNS"),
            ([{**camera, "rtsp_url": "http://camera/"}], "rtsp://"),
            (
                [
                    {**camera, **shared, "name": "Gate"},
                    {**camera, "name": "Gate", "camera_id": str(uuid4())},
                ],
                "names must be distinct",
            ),
        ):
            with self.subTest(message=message):
                self.config["cameras"] = cameras
                with self.assertRaisesRegex(RuntimeError, message):
                    install.validate(self.config)

    def test_subprocess_timeout_exits_nonzero_without_reset(self):
        with patch(
            "customer_install.subprocess.run",
            side_effect=subprocess.TimeoutExpired(["kubectl"], 3),
        ):
            code, output = self.cli("deploy")
        self.assertEqual(code, 1)
        self.assertIn("timed out", output)
        self.assertEqual(self.mutations(), [])

    def test_current_context_is_resolved_once(self):
        cluster = install.Cluster(self.config, None, 3)
        cluster.run("get", "pods")
        cluster.run("get", "jobs")
        self.assertEqual(cluster.context, "fixture-context")
        resolutions = [
            call
            for call in self.runner.mock_calls
            if call.args
            and call.args[0]
            == [
                "kubectl",
                "config",
                "current-context",
            ]
        ]
        self.assertEqual(len(resolutions), 1)

    def test_admin_secret_identity_and_ip_ingress(self):
        endpoint = self.config["endpoint"]
        endpoint.pop("certificate_file")
        endpoint.pop("key_file")
        cluster = Mock(config=self.config)
        secret = {
            "type": "kubernetes.io/tls",
            "data": {
                "tls.crt": base64.b64encode(self.cert.read_bytes()).decode(),
                "tls.key": base64.b64encode(self.key.read_bytes()).decode(),
            },
        }
        cluster.run.return_value.stdout = json.dumps(secret)
        for host in ("192.0.2.8", "2001:db8::8"):
            endpoint["host"] = host
            install.validate(self.config)
            nginx, writes, ingress = install.endpoint_resources(cluster)
            self.assertFalse(writes)
            self.assertIn(install.authority(host), nginx)
            self.assertNotIn("host", ingress["spec"]["rules"][0])
            self.assertEqual(
                ingress["spec"]["tls"], [{"secretName": "dashboard-tls"}]
            )
        cluster.run.assert_called_with(
            "get", "secret", "dashboard-tls", "-o", "json", sensitive=True
        )

    def test_developer_feed_requires_an_api_route_in_the_nginx_template(self):
        self.config["developer_feed"] = True
        cluster = Mock(config=self.config)
        nginx, _, _ = install.endpoint_resources(cluster)
        self.assertIn("location /developer/ {", nginx)
        with patch.object(Path, "read_text", return_value="server {}"):
            with self.assertRaisesRegex(RuntimeError, "nginx API route"):
                install.endpoint_resources(cluster)

    def test_certificate_mismatch_precedes_mutation(self):
        self.config["endpoint"]["host"] = "wrong.example.org"
        code, output = self.cli("deploy")
        self.assertEqual(code, 1)
        self.assertIn("certificate SAN", output)
        self.assertEqual(self.mutations(), [])

    def course_staging(self):
        users = Path(self.report_dir.name) / "users"
        users.write_text("company2:fixture")
        self.config.update(
            prepared_namespace=True, course_managed=True, storage_class=""
        )
        self.config["endpoint"] = {
            "host": "dashboard.example.org",
            "ingress_class": "nginx-public",
            "login": "basic",
            "htpasswd_file": str(users),
        }
        self.namespace["metadata"].update(uid="namespace-uid", labels={})
        data = {"namespace_uid": "namespace-uid"}
        for name, claim in resources.COURSE_CLAIMS.items():
            uid = f"{name}-uid"
            data[claim] = uid
            self.pvcs.append(
                resources.resource(
                    "PersistentVolumeClaim",
                    claim,
                    {
                        "accessModes": ["ReadWriteOnce"],
                        "resources": {
                            "requests": {
                                "storage": self.config["storage"][name]
                            }
                        },
                    },
                    status={"phase": "Bound"},
                )
            )
            self.pvcs[-1]["metadata"]["uid"] = uid
        self.course_marker = resources.resource(
            "ConfigMap", install.STAGING_MARKER, data=data, immutable=True
        )
        self.prepared_ingress = install.endpoint_resources(
            Mock(config=self.config)
        )[2]

    def test_course_deploy_rolls_part3_when_ai_secret_revision_changes(self):
        self.course_staging()
        self.existing_credentials = resources.credentials(self.config)
        for revision in (None, "17", "18"):
            self.ai_revision = revision
            self.items.clear()
            code, output = self.cli("deploy")
            self.assertEqual(code, 0, output)
            part3 = next(
                item
                for item in self.items
                if (item["kind"], item["metadata"]["name"])
                == ("Deployment", "part3")
            )
            self.assertEqual(
                part3["spec"]["template"]["metadata"]["annotations"].get(
                    "analytics-system/part3-ai-revision"
                ),
                revision,
            )

    def test_course_reader_jobs_reconcile_before_rollout_and_clean_after(self):
        self.course_staging()
        self.existing_credentials = resources.credentials(self.config)
        self.reader_secret = None
        self.influx_auths.append(
            {
                "id": "0000000000000004",
                "orgID": "0000000000000000",
                "description": resources.INFLUX_READER_DESCRIPTION,
                "status": "inactive",
            }
        )
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        self.assertFalse(any(call[0] == "exec" for call in self.calls))
        roles = [i for i in self.items if i["kind"] == "Role"]
        self.assertEqual(len(roles), 1)
        self.assertEqual(
            roles[0]["rules"],
            [
                {
                    "apiGroups": [""],
                    "resources": ["secrets"],
                    "resourceNames": [resources.INFLUX_READER_SECRET],
                    "verbs": ["get", "patch"],
                }
            ],
        )
        names = [i["metadata"]["name"] for i in self.items]
        jobs = [
            i
            for i in self.items
            if i["kind"] == "Job"
            and i["metadata"]["name"].startswith(
                resources.INFLUX_READER_JOB + "-"
            )
        ]
        self.assertEqual(len(jobs), 2)
        self.assertLess(
            names.index(jobs[0]["metadata"]["name"]), names.index("part3")
        )
        self.assertGreater(
            names.index(jobs[1]["metadata"]["name"]), names.index("part3")
        )
        self.assertEqual(
            jobs[1]["spec"]["template"]["spec"]["containers"][0]["command"][
                -1
            ],
            self.reader_id,
        )

    def test_course_preflight_checks_permissions_without_writes(self):
        self.course_staging()
        self.assertEqual(self.cli("preflight")[0], 0)
        self.assertEqual(self.mutations(), [])
        self.assertTrue(any("--dry-run=server" in call for call in self.calls))
        self.assertFalse(
            any("--subresource=exec" in call for call in self.calls)
        )
        for permission in (
            ("patch", "statefulsets.apps"),
            ("get", "pods/postgres-0"),
            ("get", "pods/influxdb-0"),
            ("create", "serviceaccounts"),
            ("patch", "roles.rbac.authorization.k8s.io"),
            ("create", "rolebindings.rbac.authorization.k8s.io"),
            ("delete", "deployments.apps/ingestion"),
            ("delete", "secrets/camera-credentials"),
            ("delete", "services/ingestion"),
            ("delete", "configmaps/camera-snapshot-ca"),
            ("watch", "services/ingestion"),
            ("get", "pods", "--subresource=log"),
            ("patch", "jobs.batch"),
            ("list", "statefulsets.apps"),
        ):
            with self.subTest(permission=permission):
                self.denied = permission
                code, output = self.cli("preflight")
                self.assertEqual(code, 1)
                self.assertIn(
                    f"Missing Kubernetes permission: {' '.join(permission)}",
                    output,
                )
                self.assertEqual(self.mutations(), [])

    def test_prepared_customer_namespace_uses_reader_job_and_reuses_token(
        self,
    ):
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        token = self.reader_secret[resources.INFLUX_READER_TOKEN]
        del self.reader_secret[resources.INFLUX_READER_ID]
        self.reader_writes.clear()
        self.calls.clear()

        self.config["prepared_namespace"] = True
        self.existing_credentials = resources.credentials(self.config)
        users = Path(self.report_dir.name) / "users"
        users.write_text("operator:fixture")
        self.config["endpoint"].update(login="basic", htpasswd_file=str(users))
        self.prepared_ingress = install.endpoint_resources(
            Mock(config=self.config)
        )[2]
        for name in resources.DATABASES:
            self.pvcs.append(
                resources.resource(
                    "PersistentVolumeClaim",
                    resources.database_claim(self.config, name),
                    {
                        "accessModes": ["ReadWriteOnce"],
                        "storageClassName": self.config["storage_class"],
                        "resources": {
                            "requests": {
                                "storage": self.config["storage"][name]
                            }
                        },
                    },
                    status={"phase": "Bound"},
                )
            )

        for permission in (
            ("patch", "rolebindings.rbac.authorization.k8s.io"),
            ("watch", "jobs.batch"),
        ):
            with self.subTest(permission=permission):
                self.denied = permission
                code, output = self.cli("deploy")
                self.assertEqual(code, 1)
                self.assertIn("Missing Kubernetes permission", output)
                self.assertEqual(self.mutations(), [])
        self.denied = ("create", "pods", "--subresource=exec")
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        self.assertTrue(any("--dry-run=server" in call for call in self.calls))
        self.assertNotIn(("auth", "can-i", *self.denied), self.calls)
        self.assertFalse(any(call[0] == "exec" for call in self.calls))
        self.assertEqual(self.reader_writes, [])
        self.assertEqual(
            self.reader_secret[resources.INFLUX_READER_TOKEN], token
        )
        self.assertEqual(
            base64.b64decode(
                self.reader_secret[resources.INFLUX_READER_ID]
            ).decode(),
            self.reader_id,
        )

    def test_course_mode_rejects_unapproved_claim_identity(self):
        self.course_staging()
        marker = self.course_marker
        self.course_marker = None
        self.assertEqual(self.cli("preflight")[0], 1)
        self.course_marker = marker
        self.pvcs[0]["metadata"]["uid"] = "replacement"
        code, output = self.cli("preflight")
        self.assertEqual(code, 1)
        self.assertIn("opt-in does not match", output)
        self.assertEqual(self.mutations(), [])

    def test_course_mode_uses_controller_tls_and_retains_claims(self):
        self.course_staging()
        self.existing_credentials = resources.credentials(self.config)
        spec = self.prepared_ingress["spec"]
        self.assertEqual(spec["tls"], [{"hosts": ["dashboard.example.org"]}])
        spec["tls"][0]["secretName"] = "unexpected-tls"
        code, output = self.cli("deploy")
        self.assertEqual(code, 1)
        self.assertIn("Prepared frontend ingress differs", output)
        self.assertEqual(self.mutations(), [])
        del spec["tls"][0]["secretName"]
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        statefulsets = [i for i in self.items if i["kind"] == "StatefulSet"]
        self.assertEqual(len(statefulsets), 2)
        for item in statefulsets:
            pod = item["spec"]["template"]["spec"]
            name = item["metadata"]["name"]
            self.assertNotIn("volumeClaimTemplates", item["spec"])
            self.assertEqual(
                pod["volumes"][0]["persistentVolumeClaim"]["claimName"],
                resources.COURSE_CLAIMS[name],
            )
            self.assertEqual(
                pod["containers"][0]["volumeMounts"][0]["subPath"],
                resources.COURSE_DATA_DIRECTORY,
            )
            if name == "postgres":
                self.assertEqual(
                    pod["initContainers"][0]["volumeMounts"],
                    [{"name": "data", "mountPath": "/retained"}],
                )
        self.assertFalse(
            any(
                i["kind"] in ("Ingress", "Namespace", "PersistentVolumeClaim")
                for i in self.items
            )
        )

    def test_prepared_workloads_mount_existing_claims(self):
        self.config["prepared_namespace"] = True
        for item in resources.databases(self.config):
            if item["kind"] == "StatefulSet":
                name = item["metadata"]["name"]
                spec = item["spec"]
                self.assertNotIn("volumeClaimTemplates", spec)
                self.assertEqual(
                    spec["template"]["spec"]["volumes"],
                    [
                        {
                            "name": "data",
                            "persistentVolumeClaim": {
                                "claimName": f"data-{name}-0"
                            },
                        }
                    ],
                )

    def test_prepared_namespace_refuses_deletion(self):
        self.config["prepared_namespace"] = True
        self.config["endpoint"].update(login="basic", htpasswd_file="users")
        code, output = self.cli(
            "uninstall", "--confirm", "analytics-system", "--delete-data"
        )
        self.assertEqual(code, 1)
        self.assertIn("deletion is disabled", output)
        self.assertEqual(self.mutations(), [])

    def test_camera_free_deploy_uses_only_internal_services_and_release_images(
        self,
    ):
        code, output = self.cli("deploy")
        self.assertEqual(code, 0, output)
        self.assertIn("https://dashboard.example.org/", output)
        self.assertIn("not end-to-end acceptance", output)
        serialized = json.dumps(self.items)
        self.assertNotIn("gitlab-registry", serialized)
        self.assertNotIn("liu.se", serialized)
        self.assertNotIn("imagePullSecrets", serialized)
        self.assertTrue(any(i["kind"] == "Ingress" for i in self.items))
        for item in self.items:
            if item["kind"] == "Service":
                self.assertEqual(item["spec"]["type"], "ClusterIP")
            if item["kind"] in ("Deployment", "StatefulSet", "Job"):
                pod = item["spec"]["template"]["spec"]
                self.assertEqual(
                    pod["automountServiceAccountToken"],
                    pod.get("serviceAccountName")
                    == resources.INFLUX_READER_JOB,
                )
                for container in pod["containers"]:
                    self.assertIn(
                        container["image"], self.config["images"].values()
                    )
            if item["kind"] == "Deployment":
                self.assertNotEqual(item["metadata"]["name"], "ingestion")
        mutations = self.mutations()
        self.assertFalse(
            any(call[:2] == ("delete", "namespace") for call in mutations)
        )
        self.assertFalse(any("pvc" in call for call in mutations))
        self.assertFalse(
            any("staging-reset" in str(call) for call in mutations)
        )
        self.assertNotIn("fixture_secret_", output)

    def test_existing_credentials_are_reused(self):
        self.existing_credentials = resources.credentials(self.config)
        code, output = self.cli("start")
        self.assertEqual(code, 0, output)
        self.assertFalse(
            any(
                i["kind"] == "Secret"
                and i["metadata"]["name"] == "database-credentials"
                for i in self.items
            )
        )

    def test_guided_deploy_creates_namespace_and_both_secrets(self):
        self.namespace = None
        self.config["image_pull_secret"] = "customer-registry-pull"
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "config.json"

            def load_bundle():
                self.assertFalse(path.exists())
                self.assertEqual(self.mutations(), [])

            importer = Mock(side_effect=load_bundle)
            install.deploy(
                self.cluster(),
                setup_config=path,
                registry_auth={"auths": {"registry.example.org": {}}},
                load_bundle=importer,
            )
            importer.assert_called_once_with()
            self.assertEqual(install.read_json(path), self.config)
            self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)
        self.assertEqual(
            [
                (item["kind"], item["metadata"]["name"])
                for item in self.items[:3]
            ],
            [
                ("Namespace", self.config["namespace"]),
                ("Secret", "database-credentials"),
                ("Secret", "customer-registry-pull"),
            ],
        )

    def test_mismatched_credentials_block_deployment_without_disclosure(self):
        self.existing_credentials = {"POSTGRES_PASSWORD": "private-base64"}
        code, output = self.cli("deploy")
        self.assertEqual(code, 1)
        self.assertIn("credentials differ", output)
        self.assertNotIn("private-base64", output)
        self.assertEqual(self.mutations(), [])

    def test_retained_pvc_without_credentials_blocks_reinitialization(self):
        self.pvcs = [{"metadata": {"name": "data-postgres-0"}}]
        code, output = self.cli("deploy")
        self.assertEqual(code, 1)
        self.assertIn("credentials", output)
        self.assertEqual(self.mutations(), [])

    def test_namespace_adoption_is_refused(self):
        self.namespace["metadata"]["labels"] = {}
        code, output = self.cli("deploy")
        self.assertEqual(code, 1)
        self.assertIn("ownership", output)
        self.assertEqual(self.mutations(), [])

    def test_missing_storage_and_permissions_fail_before_mutation(self):
        for missing_storage in (True, False):
            with self.subTest(storage=missing_storage):
                self.default_storage = not missing_storage
                self.denied = (
                    None if missing_storage else ("create", "secrets")
                )
                code, output = self.cli("deploy")
                self.assertEqual(code, 1)
                self.assertTrue(
                    "StorageClass" in output or "permission" in output
                )
                self.assertEqual(self.mutations(), [])

    def test_failed_rollout_returns_nonzero_and_diagnostics_without_reset(
        self,
    ):
        self.fail_command = lambda args: (
            args[:3] == ("rollout", "status", "statefulset/postgres")
        )
        code, output = self.cli("deploy")
        self.assertEqual(code, 1)
        self.assertIn("injected failure", output)
        self.assertIn("logs POD", output)
        self.assertFalse(any(call[0] == "delete" for call in self.calls))

    def test_stopped_stack_is_not_reported_as_ready(self):
        self.replicas = 0
        code, output = self.cli("status")
        self.assertEqual(code, 1)
        self.assertIn("stopped", output)
        self.assertNotIn("Dashboard access", output)

    def test_sensitive_kubectl_errors_suppress_server_echo(self):
        cluster = self.cluster()
        with patch(
            "customer_install.subprocess.run",
            return_value=subprocess.CompletedProcess(
                [], 1, "", "secret-server-echo"
            ),
        ):
            with self.assertRaises(RuntimeError) as raised:
                cluster.apply(
                    resources.resource("Secret", "test"), sensitive=True
                )
        self.assertNotIn("secret-server-echo", str(raised.exception))

    def test_job_failure_and_timeout_are_bounded(self):
        cluster = self.cluster()
        self.job_status = {"failed": 1}
        with self.assertRaisesRegex(RuntimeError, "failed"):
            cluster.wait_job("fixture-job")
        pods = subprocess.CompletedProcess(
            [], 0, "fixture-job-pod 0/1 ImagePullBackOff 0 3s\n", ""
        )
        with (
            patch("customer_install.time.monotonic", side_effect=[0, 4]),
            patch.object(cluster, "run", return_value=pods) as run,
        ):
            with self.assertRaisesRegex(
                RuntimeError,
                r"(?s)Timed out.*ImagePullBackOff.*registry access",
            ):
                cluster.wait_job("fixture-job")
        run.assert_called_once_with(
            "get",
            "pods",
            "-l",
            "job-name=fixture-job",
            "--no-headers",
            allowed_failure=True,
        )


class ReplayAndRemovalTests(OfflineTest):
    def test_course_receipts_require_all_tracks_in_one_completed_cycle(self):
        expected = {"new-a", "new-b"}
        completion = {
            "msg": "processing_cycle_completed",
            "cycle_id": "current",
        }
        group = {
            "msg": "processing_group",
            "cycle_id": "current",
            "rule": "fast_movement",
        }

        def log(*records):
            return "non-JSON line\n" + "\n".join(
                json.dumps(record) for record in records
            )

        partial = dict(
            group, tracks=[{"track_id": "new-a"}, {"track_id": "old-b"}]
        )
        full = dict(
            group, tracks=[{"track_id": "new-a"}, {"track_id": "new-b"}]
        )
        self.assertIsNone(
            install.completed_replay_cycle(log(partial, completion), expected)
        )
        self.assertIsNone(install.completed_replay_cycle(log(full), expected))
        self.assertEqual(
            install.completed_replay_cycle(log(full, completion), expected),
            "current",
        )

    def test_course_receipts_use_replacement_pod_and_velocity_tracks(self):
        def pod(name, **fields):
            return {
                "metadata": {"name": name, "uid": name, **fields},
                "status": {"phase": "Running"},
            }

        expected = {
            "tracks": [
                {
                    "id": "moving",
                    "events": [{"event_type": "velocity_of_object"}],
                },
                {"id": "still", "events": []},
                {
                    "id": "head",
                    "baselines": False,
                    "events": [{"event_type": "velocity_of_object"}],
                },
            ]
        }
        report = {
            "run_id": "run",
            "track_ids": {
                "moving": "run-moving",
                "still": "run-still",
                "head": "run-head",
            },
        }
        cluster = Mock()
        cluster.run.side_effect = [
            Mock(returncode=1),
            Mock(returncode=0, stdout="new pod logs"),
        ]
        with (
            patch.object(
                install,
                "part2_pods",
                return_value=[
                    pod("previous"),
                    pod("terminating", deletionTimestamp="now"),
                    pod("replacement"),
                ],
            ),
            patch.object(install, "read_json", return_value=expected),
            patch.object(
                install, "completed_replay_cycle", return_value="cycle"
            ) as check,
            patch.object(install.time, "sleep"),
            patch.object(Path, "write_text") as write,
        ):
            install.verify_staging_replay(cluster, report, {"previous"})

        self.assertEqual(cluster.run.call_count, 2)
        cluster.run.assert_called_with(
            "logs", "pod/replacement", allowed_failure=True
        )
        check.assert_called_once_with("new pod logs", {"run-moving"})
        self.assertEqual(
            json.loads(write.call_args.args[0])["tracks"], ["run-moving"]
        )

    def test_replay_exports_original_report_without_overwriting_previous_runs(
        self,
    ):
        with patch.object(install.time, "sleep") as sleep:
            for _ in range(2):
                code, output = self.cli("replay")
                self.assertEqual(code, 0, output)
        self.assertEqual(
            [call.args for call in sleep.call_args_list], [(5,), (5,)]
        )
        runs = [
            item["spec"]["template"]["spec"]["containers"][0]["env"]
            for item in self.items
            if item["metadata"]["name"] == "demo-replay"
        ]
        self.assertEqual(len(runs), 2)
        self.assertTrue(
            all(
                {"name": "DEMO_REPLAY_RUN_ID", "value": "prefix"} in run
                for run in runs
            )
        )
        paths = list(Path(self.report_dir.name).glob("*.json"))
        self.assertEqual(len(paths), 2)
        for path in paths:
            self.assertEqual(json.loads(path.read_text()), self.report)
            self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)

    def test_replay_exports_shared_raw_json_report(self):
        self.report_logs = (
            "Ordinary log line\n" + json.dumps(self.report) + "\n"
        )
        with patch.object(install.time, "sleep"):
            code, output = self.cli("replay")
        self.assertEqual(code, 0, output)
        paths = list(Path(self.report_dir.name).glob("*.json"))
        self.assertEqual(len(paths), 1)
        self.assertEqual(json.loads(paths[0].read_text()), self.report)

    def test_invalid_report_fails_replay_and_still_restores_normal_mode(self):
        wrong_fixture = dict(self.report, fixture_sha256="0" * 64)
        wrong_run = dict(self.report, run_id="another-run")
        wrong_track = dict(self.report, track_ids={"a": "another-run-a"})
        for logs in (
            "",
            "DEMO_REPLAY_REPORT={",
            self.report_logs * 2,
            self.report_logs + json.dumps(self.report),
            json.dumps(wrong_fixture),
            json.dumps(wrong_run),
            json.dumps(wrong_track),
            "DEMO_REPLAY_REPORT=" + json.dumps(wrong_fixture),
        ):
            with self.subTest(logs=logs):
                self.calls.clear()
                self.report_logs = logs
                code, output = self.cli("replay")
                self.assertEqual(code, 1)
                self.assertIn("Replay report missing or invalid", output)
                self.assertTrue(
                    any(
                        "DEMO_BASELINE_STUBS=false" in call
                        for call in self.calls
                    )
                )
                self.assertFalse(
                    list(Path(self.report_dir.name).glob("*.json"))
                )

    def test_report_write_failure_still_restores_normal_mode(self):
        with patch.object(
            install.tempfile,
            "NamedTemporaryFile",
            side_effect=OSError("disk full"),
        ):
            code, output = self.cli("replay")
        self.assertEqual(code, 1)
        self.assertIn("disk full", output)
        self.assertTrue(
            any("DEMO_BASELINE_STUBS=false" in call for call in self.calls)
        )

    def test_failed_job_cancellation_still_attempts_baseline_restoration(self):
        cluster = self.cluster()
        self.job_status = {"failed": 1}
        original = cluster.run
        deletions = 0

        def fail_cancel(*args, **kwargs):
            nonlocal deletions
            if args[:3] == ("delete", "job", "demo-replay"):
                deletions += 1
                if deletions == 2:
                    raise RuntimeError("fixture cancellation failed")
            return original(*args, **kwargs)

        with (
            patch.object(cluster, "run", side_effect=fail_cancel),
            redirect_stdout(io.StringIO()),
        ):
            with self.assertRaisesRegex(
                RuntimeError, "Job demo-replay failed"
            ):
                install.demo(cluster)
        self.assertTrue(
            any("DEMO_BASELINE_STUBS=false" in call for call in self.calls)
        )

    def test_cleanup_failure_does_not_mask_primary_error(self):
        cluster = self.cluster()
        self.job_status = {"failed": 1}
        real_mode = install.baseline_mode

        def mode(target, enabled):
            if not enabled:
                raise RuntimeError("cleanup failed")
            real_mode(target, enabled)

        output = io.StringIO()
        with (
            patch.object(install, "baseline_mode", side_effect=mode),
            redirect_stdout(output),
            redirect_stderr(output),
        ):
            with self.assertRaisesRegex(
                RuntimeError, "Job demo-replay failed"
            ):
                install.demo(cluster)
        self.assertIn("Original replay error preserved", output.getvalue())

    def test_request_timeout_controls_api_and_process_budget(self):
        cluster = self.cluster()
        cluster.request_timeout = 240
        response = subprocess.CompletedProcess([], 0, "", "")
        with patch.object(
            install.subprocess, "run", return_value=response
        ) as run:
            cluster.run("get", "pods")
        args, kwargs = run.call_args
        self.assertIn("--request-timeout=240s", args[0])
        self.assertEqual(kwargs["timeout"], 270)

    def test_cleanup_failure_after_success_is_not_reported_as_success(self):
        cluster = self.cluster()
        original = install.baseline_mode

        def mode(target, enabled):
            if not enabled:
                raise RuntimeError("fixture restoration failure")
            original(target, enabled)

        with (
            patch.object(install, "baseline_mode", side_effect=mode),
            patch.object(install.time, "sleep"),
            redirect_stdout(io.StringIO()),
        ):
            with self.assertRaisesRegex(RuntimeError, "cleanup incomplete"):
                install.demo(cluster)

    def test_legacy_flag_owner_is_relinquished_without_force(self):
        cluster = self.cluster()
        fields = {
            "metadata": {
                "managedFields": [
                    {
                        "manager": "analytics-customer-install",
                        "operation": "Update",
                        "fieldsV1": {"DEMO_BASELINE_STUBS": {}},
                    }
                ]
            }
        }
        original = cluster.run

        def run(*args, **kwargs):
            if args[:3] == ("get", "deployment", "part2"):
                return subprocess.CompletedProcess(
                    [], 0, json.dumps(fields), ""
                )
            return original(*args, **kwargs)

        with patch.object(cluster, "run", side_effect=run) as calls:
            install.migrate_baseline_owner(cluster)
        self.assertIn(
            "--show-managed-fields=true", calls.call_args_list[0].args
        )
        self.assertTrue(
            any("DEMO_BASELINE_STUBS-" in call for call in self.calls)
        )
        self.assertFalse(
            any("--force-conflicts" in call for call in self.calls)
        )

    def test_destructive_flags_are_rejected_for_other_commands(self):
        for command in ("init", "deploy", "start", "status", "replay", "stop"):
            with self.subTest(command=command):
                code, _ = self.cli(command, "--delete-data")
                self.assertEqual(code, 1)
                self.assertEqual(self.calls, [])

    def test_replay_restores_normal_mode_after_success_and_failure(self):
        for failure in (False, True):
            with self.subTest(failure=failure):
                self.calls.clear()
                self.job_status = (
                    {"failed": 1} if failure else {"succeeded": 1}
                )
                with patch("customer_install.time.sleep"):
                    code, output = self.cli("replay")
                self.assertEqual(code, int(failure), output)
                env_calls = [
                    call
                    for call in self.calls
                    if any(v.startswith("DEMO_BASELINE_STUBS=") for v in call)
                ]
                self.assertIn("DEMO_BASELINE_STUBS=true", env_calls[0])
                self.assertIn("DEMO_BASELINE_STUBS=false", env_calls[-1])
                self.assertFalse(
                    any(
                        "pvc" in call or "namespace" in call
                        for call in self.mutations()
                    )
                )

    def test_interrupted_replay_cancels_job_before_restoring_normal_mode(self):
        cluster = self.cluster()

        def interrupt_replay(name):
            if name == "demo-replay":
                raise KeyboardInterrupt

        with (
            patch.object(cluster, "wait_job", side_effect=interrupt_replay),
            redirect_stdout(io.StringIO()),
        ):
            with self.assertRaises(KeyboardInterrupt):
                install.demo(cluster)
        cancel = [
            index
            for index, call in enumerate(self.calls)
            if call[:3] == ("delete", "job", "demo-replay")
        ]
        restore = next(
            index
            for index, call in enumerate(self.calls)
            if "DEMO_BASELINE_STUBS=false" in call
        )
        self.assertGreaterEqual(len(cancel), 2)
        self.assertLess(cancel[-1], restore)

    def test_replay_gives_the_camera_its_demo_zone_first(self):
        # Not the default of demo-camera.sql, so the test shows that the
        # installation's timezone is passed on.
        self.config["timezone"] = "Europe/London"
        with patch("customer_install.time.sleep"):
            code, output = self.cli("replay")
        self.assertEqual(code, 0, output)
        jobs = [item for item in self.items if item["kind"] == "Job"]
        self.assertEqual(
            [job["metadata"]["name"] for job in jobs],
            ["demo-camera", "demo-zone", "demo-replay"],
        )
        camera = self.config["camera_id"]
        containers = [
            job["spec"]["template"]["spec"]["containers"][0] for job in jobs
        ]
        self.assertIn(f"--set=camera_id={camera}", containers[0]["command"])
        # The camera gets Part 2's TIMEZONE, as Part 2 stores it.
        self.assertIn("--set=timezone=Europe/London", containers[0]["command"])
        self.assertEqual(
            containers[1]["command"][-2:], ["--camera-id", camera]
        )
        self.assertIn(
            {"name": "CAMERA_ID", "value": camera}, containers[2]["env"]
        )
        zone_files = next(
            item["data"]
            for item in self.items
            if item["metadata"]["name"] == "demo-zone"
            and item["kind"] == "ConfigMap"
        )
        self.assertEqual(
            sorted(zone_files),
            ["demo-camera.sql", "demo_zone.py", "expectations.json"],
        )

    def test_part1_is_confirmed_before_every_replay_also_a_retry(self):
        # A retry finds the zone saved by a try that may have failed
        # before Part 1 got it, so created_zones is empty here.
        self.zone_logs = '{"created_zones": []}'
        with patch("customer_install.time.sleep"):
            code, output = self.cli("replay")
        self.assertEqual(code, 0, output)
        calls = [call[:3] for call in self.calls]
        # Part 3 sends all zones to Part 1 when it starts.
        restart = calls.index(("rollout", "restart", "deployment/part3"))
        part1 = next(
            i
            for i, call in enumerate(calls)
            if call[:2] == ("logs", "deployment/part1")
        )
        replay = calls.index(("delete", "job", "demo-replay"))
        self.assertLess(restart, part1)
        self.assertLess(part1, replay)

    def test_no_replay_starts_while_part1_lacks_the_zone(self):
        self.part1_logs = '{"msg":"listening"}'
        with patch("customer_install.time.sleep"):
            code, output = self.cli("replay")
        self.assertEqual(code, 1)
        self.assertIn("Part 1 did not get the demo zone", output)
        self.assertNotIn(
            ("delete", "job", "demo-replay"), [c[:3] for c in self.calls]
        )

    def test_live_ingestion_prevents_synthetic_replay(self):
        self.camera_running = True
        code, output = self.cli("replay")
        self.assertEqual(code, 1)
        self.assertIn("Live ingestion", output)
        self.assertEqual(self.mutations(), [])

    def test_uninstall_requires_exact_confirmation_even_without_data_deletion(
        self,
    ):
        for flags in ((), ("--delete-data",), ("--confirm", "wrong")):
            with self.subTest(flags=flags):
                code, _ = self.cli("uninstall", *flags)
                self.assertEqual(code, 1)
                self.assertEqual(self.mutations(), [])

    def test_default_uninstall_retains_credentials_and_pvcs(self):
        code, output = self.cli("uninstall", "--confirm", "analytics-system")
        self.assertEqual(code, 0, output)
        deletes = [call for call in self.calls if call[0] == "delete"]
        self.assertEqual(len(deletes), 1)
        self.assertNotIn("secrets", deletes[0][1])
        self.assertNotIn("pvc", deletes[0][1])
        self.assertNotEqual(deletes[0][1], "namespace")
        self.assertIn(install.SELECTOR, deletes[0])

    def test_explicit_destructive_uninstall_deletes_only_owned_namespace(self):
        code, output = self.cli(
            "uninstall", "--confirm", "analytics-system", "--delete-data"
        )
        self.assertEqual(code, 0, output)
        deletes = [call for call in self.calls if call[0] == "delete"]
        self.assertEqual(
            deletes[0][:3], ("delete", "namespace", "analytics-system")
        )
        self.namespace["metadata"]["labels"] = {}
        self.calls.clear()
        code, _ = self.cli(
            "uninstall", "--confirm", "analytics-system", "--delete-data"
        )
        self.assertEqual(code, 1)
        self.assertEqual(self.mutations(), [])

    def test_stop_waits_for_apps_before_stopping_databases(self):
        code, output = self.cli("stop")
        self.assertEqual(code, 0, output)
        first_db = next(
            i
            for i, call in enumerate(self.calls)
            if call[:2] == ("scale", "statefulset/postgres")
        )
        app_wait = next(
            i
            for i, call in enumerate(self.calls)
            if call[0] == "wait" and "part1" in str(call)
        )
        self.assertLess(app_wait, first_db)
        self.assertFalse(any(call[0] == "delete" for call in self.calls))


if __name__ == "__main__":
    unittest.main()
