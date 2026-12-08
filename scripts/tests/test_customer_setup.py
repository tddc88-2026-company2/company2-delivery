"""Check the guided routes without modifying a customer cluster."""

from argparse import Namespace
from contextlib import chdir, redirect_stdout, redirect_stderr
import base64
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import Mock, patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import customer_build
import customer_install as install
import customer_resources as resources
import customer_setup as setup


class SetupTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        scripts = self.root / "scripts"
        scripts.mkdir()
        config = install.read_json(
            install.SCRIPT_DIR / "customer-config.example.json"
        )
        config["release"] = {"tag": "v1.0", "commit": "a" * 40}
        config["images"] = {
            name: f"registry.example.org/team/{name}@sha256:" + "b" * 64
            for name in install.IMAGES
        }
        self.write(scripts / "customer-config.example.json", config)
        self.inventory = {
            "version": "v1.0",
            "source_commit": "a" * 40,
            "platform": "linux/amd64",
            "images": {
                name: {"reference": ref}
                for name, ref in config["images"].items()
            },
        }
        self.write(self.root / "release-inventory.json", self.inventory)
        self.addCleanup(patch.stopall)
        patch.object(install, "ROOT", self.root).start()
        patch.object(install, "SCRIPT_DIR", scripts).start()
        patch.object(setup, "VM_DIR", self.root / "default-vm").start()
        patch.object(install, "validate_endpoint_certificate").start()
        patch.object(
            setup.shutil, "which", return_value="/usr/bin/tool"
        ).start()
        patch.object(setup.platform, "system", return_value="Linux").start()
        patch.object(setup.platform, "machine", return_value="x86_64").start()
        patch.object(
            setup.platform,
            "freedesktop_os_release",
            return_value={"ID": "ubuntu", "VERSION_ID": "24.04"},
        ).start()
        self.run = patch.object(setup.subprocess, "run").start()
        patch.object(setup.vm, "required_tools").start()
        patch.object(setup.vm, "check_ports").start()
        self.real_deploy = setup.deploy_setup
        self.deploy = patch.object(setup, "deploy_setup").start()
        self.real_vm = setup.vm_setup
        self.vm = patch.object(setup, "vm_setup").start()
        self.real_smoke = install.smoke_demo
        self.smoke = patch.object(install, "smoke_demo").start()
        self.certificate = self.root / "dashboard.crt"
        self.key = self.root / "dashboard.key"
        self.certificate.touch()
        self.key.touch()

    def write(self, path, value):
        path.write_text(json.dumps(value))

    def invoke(self, name, flags, answers=(), command="setup"):
        config = self.root / f"{name}.json"
        stdout, stderr = io.StringIO(), io.StringIO()
        with (
            patch.object(
                sys,
                "argv",
                [
                    "customer_install.py",
                    command,
                    "--config",
                    str(config),
                    *flags,
                ],
            ),
            patch("builtins.input", side_effect=answers) as prompts,
            redirect_stdout(stdout),
            redirect_stderr(stderr),
        ):
            status = install.main()
        return status, prompts.call_count, stdout.getvalue(), stderr.getvalue()

    def artifacts(self, platform="linux/amd64", digest="c"):
        bundle = self.root / "images.tar"
        inventory = self.root / "registry.json"
        self.write(inventory, {**self.inventory, "platform": "linux/arm64"})
        bundle_images = self.inventory["images"].copy()
        with tarfile.open(bundle, "w") as archive:
            for name in set(install.IMAGES) - set(resources.DATABASES):
                bundle_images[name] = {
                    "reference": f"{resources.LOCAL_IMAGES}/{name}@sha256:"
                    + digest * 64
                }
                entry = tarfile.TarInfo(name + ".tar")
                entry.size = 1
                archive.addfile(entry, io.BytesIO(b"x"))
            data = json.dumps(
                {
                    **self.inventory,
                    "images": bundle_images,
                    "platform": platform,
                }
            ).encode()
            entry = tarfile.TarInfo("customer-images.json")
            entry.size = len(data)
            archive.addfile(entry, io.BytesIO(data))
        return str(bundle), str(inventory)

    def guest_flags(self, *extra):
        return [
            "--context",
            "fixture",
            "--host",
            "localhost",
            "--certificate-file",
            str(self.certificate),
            "--key-file",
            str(self.key),
            *extra,
        ]

    def test_existing_cluster_route_is_gone(self):
        stdout, stderr = io.StringIO(), io.StringIO()
        with (
            patch.object(sys, "argv", ["customer_install.py", "--help"]),
            redirect_stdout(stdout),
            self.assertRaises(SystemExit),
        ):
            install.main()
        self.assertNotIn("cluster", stdout.getvalue().split("options:")[0])
        self.assertNotIn("vm-guest-setup", stdout.getvalue())
        self.assertIn("--target {host,vm}", stdout.getvalue())
        with (
            patch.object(
                sys,
                "argv",
                ["customer_install.py", "setup", "--target", "cluster"],
            ),
            redirect_stderr(stderr),
            self.assertRaises(SystemExit) as exit,
        ):
            install.main()
        self.assertEqual(exit.exception.code, 2)
        self.assertIn("invalid choice: 'cluster'", stderr.getvalue())
        result = self.invoke(
            "context",
            ["--context", "my-kube-context", *self.guest_flags()[2:]],
        )
        self.assertEqual(result[:2], (1, 0))
        self.assertIn("Setup does not use --context", result[3])
        self.deploy.assert_not_called()
        self.vm.assert_not_called()
        self.run.assert_not_called()

    def test_existing_cluster_config_keeps_lifecycle_not_setup(self):
        config = install.new_config(None)
        path = self.root / "cluster.json"
        self.write(
            path,
            {
                **config,
                "setup_identity": {
                    "target": "cluster",
                    "images": "published",
                    "context": "my-kube-context",
                    "inventory": None,
                    "bundle": None,
                    "cluster_uid": "fixture",
                },
            },
        )
        result = self.invoke("cluster", ["--non-interactive"])
        self.assertEqual(result[:2], (1, 0))
        self.assertIn("existing-cluster installation", result[3])
        self.deploy.assert_not_called()
        with (
            patch.object(
                sys,
                "argv",
                [
                    "customer_install.py",
                    "status",
                    "--config",
                    str(path),
                    "--context",
                    "my-kube-context",
                ],
            ),
            patch.object(install, "Cluster") as cluster,
            patch.object(install, "access"),
            redirect_stdout(io.StringIO()),
        ):
            self.assertEqual(install.main(), 0)
        self.assertEqual(cluster.call_args.args[1], "my-kube-context")

    def test_vm_guest_route_reuses_setup_deployment(self):
        bundle, inventory = self.artifacts()
        # The guest user is not root, so setup checks sudo first.
        patch.object(setup.os, "geteuid", return_value=1000).start()
        result = self.invoke(
            "guest",
            self.guest_flags(
                "--images",
                "build",
                "--image-bundle",
                bundle,
                "--https-port",
                "8443",
            ),
            command="vm-guest-setup",
        )
        self.assertEqual(result[:2], (0, 0), result[3])
        self.assertIn("Destination: vm-guest (fixture)", result[2])
        self.assertIn("https://localhost:8443/", result[2])
        args, config, identity, _ = self.deploy.call_args.args
        self.assertEqual(args.target, setup.GUEST)
        self.assertEqual(identity["context"], "fixture")
        self.assertTrue(config["preloaded_images"])
        self.assertEqual(config["endpoint"]["https_port"], 8443)
        self.run.assert_called_once_with(
            ["sudo", "-n", "k3s", "--version"],
            check=True,
            stdout=subprocess.DEVNULL,
        )
        for name, flags, message in (
            (
                "guest-target",
                self.guest_flags("--target", "vm"),
                "does not take --target",
            ),
            ("guest-context", self.guest_flags()[2:], "requires --context"),
            (
                "guest-build",
                self.guest_flags("--images", "build"),
                "imports the transferred --image-bundle",
            ),
            (
                "guest-inventory",
                self.guest_flags(
                    "--images", "build", "--image-inventory", inventory
                ),
                "local --image-bundle",
            ),
        ):
            with self.subTest(name=name):
                result = self.invoke(name, flags, command="vm-guest-setup")
                self.assertEqual(result[:2], (1, 0))
                self.assertIn(message, result[3])
        self.deploy.assert_called_once()

    def test_host_installs_missing_curl(self):
        with (
            patch.object(
                setup.shutil,
                "which",
                side_effect=[
                    None,
                    "/usr/bin/curl",
                    "/usr/bin/systemctl",
                    "/usr/bin/bash",
                ],
            ),
            patch.object(setup.Path, "is_file", return_value=True),
            patch.object(setup.os, "geteuid", return_value=1000),
            patch.object(setup.vm, "apt_install") as apt,
        ):
            setup.host_tools(Namespace(non_interactive=True), "UTC")
        apt.assert_called_once_with(["curl"], privilege=("sudo", "-n"))

    def test_four_routes_with_prompts_and_flags(self):
        bundle, _ = self.artifacts()
        for target in ("host", "vm"):
            for images in ("published", "build"):
                with self.subTest(target=target, images=images):
                    name = f"{target}-{images}"
                    flags = ["--target", target, "--images", images]
                    answers = [target, images]
                    if target == "vm":
                        vm_dir = self.root / "vm"
                        flags.extend(("--vm-dir", str(vm_dir)))
                        prompt_flags = ["--vm-dir", str(vm_dir)]
                    else:
                        flags.extend(
                            (
                                "--host",
                                "dashboard.example.org",
                                "--certificate-file",
                                str(self.certificate),
                                "--key-file",
                                str(self.key),
                            )
                        )
                        prompt_flags = []
                        answers.extend(
                            (
                                "dashboard.example.org",
                                str(self.certificate),
                                str(self.key),
                            )
                        )
                    if images == "build":
                        flags.extend(("--image-bundle", bundle))
                        answers.extend(("bundle", bundle))
                    # No live camera, then Proceed.
                    answers.extend(("", ""))
                    first = self.invoke(
                        name + "-interactive", prompt_flags, answers
                    )
                    second = self.invoke(
                        name + "-automation", [*flags, "--non-interactive"]
                    )
                    self.assertEqual(first[0], 0, first[3])
                    self.assertEqual(second[0:2], (0, 0), second[3])
                    self.assertEqual(first[2], second[2])
                    self.assertIn(f"Destination: {target}", second[2])
                    self.assertIn(f"Images: {images}", second[2])
                    if target == "vm":
                        self.assertIn("https://localhost:8443/", second[2])
        self.assertEqual(self.vm.call_count, 4)
        self.assertEqual(self.deploy.call_count, 4)
        self.assertFalse(
            any(
                call.args[0][0] == "docker" for call in self.run.call_args_list
            )
        )

    def test_setup_builds_before_deploy_as_the_invoking_user(self):
        bundle, _ = self.artifacts()
        flags = [
            "--images",
            "build",
            "--host",
            "dashboard.example.org",
            "--certificate-file",
            str(self.certificate),
            "--key-file",
            str(self.key),
            "--non-interactive",
        ]
        with (
            chdir(self.root),
            patch.object(setup.os, "geteuid", return_value=501),
            patch.object(
                customer_build,
                "build",
                side_effect=lambda args: shutil.copyfile(bundle, args.output),
            ) as build,
        ):
            result = self.invoke("local-build", flags)
        self.assertEqual(result[:2], (0, 0), result[3])
        build.assert_called_once()
        self.assertEqual(build.call_args.args[0].platform, "linux/amd64")
        self.assertTrue(self.deploy.call_args.args[1]["preloaded_images"])
        self.assertEqual(self.run.call_args_list[0].args[0][0], "docker")

    def test_arm64_vm_build_and_bundle_select_the_same_guest(self):
        bundle, _ = self.artifacts(platform="linux/arm64")
        flags = [
            "--target",
            "vm",
            "--vm-dir",
            str(self.root / "arm64-vm"),
            "--images",
            "build",
            "--non-interactive",
        ]
        with (
            chdir(self.root),
            patch.object(
                customer_build,
                "build",
                side_effect=lambda args: shutil.copyfile(bundle, args.output),
            ) as build,
        ):
            result = self.invoke(
                "arm64-build", [*flags, "--platform", "linux/arm64"]
            )
            self.assertEqual(result[:2], (0, 0), result[3])
            self.assertEqual(build.call_args.args[0].platform, "linux/arm64")
            self.assertEqual(
                build.call_args.args[0].output.name,
                "customer-images-arm64.tar",
            )
            result = self.invoke(
                "arm64-bundle", [*flags, "--image-bundle", bundle]
            )
            self.assertEqual(result[:2], (0, 0), result[3])
            retry = self.invoke("arm64-build", ["--non-interactive"])
            self.assertEqual(retry[:2], (0, 0), retry[3])
            self.assertEqual(build.call_count, 1)
        self.assertEqual(self.vm.call_count, 3)
        for call in self.vm.call_args_list:
            self.assertEqual(call.args[2]["vm_architecture"], "arm64")

    def test_generated_credentials_are_safe_as_cli_arguments(self):
        random = "-" + "x" * 42
        with patch.object(
            install.secrets, "token_urlsafe", return_value=random
        ):
            config = install.new_config(None)
        for value in config["credentials"].values():
            self.assertTrue(value[0].isalnum())
            self.assertTrue(value.endswith(random))

    def test_default_and_missing_inputs(self):
        result = self.invoke("defaults", ["--non-interactive"])
        self.assertEqual(result[:2], (1, 0))
        self.assertIn("Missing Dashboard hostname", result[3])
        self.assertFalse((self.root / "defaults.json.setup.json").exists())
        result = self.invoke(
            "host", ["--target", "host", "--host", "x", "--non-interactive"]
        )
        self.assertIn("Missing TLS certificate chain", result[3])
        self.deploy.assert_not_called()
        self.vm.assert_not_called()

    def test_private_registry_filters_credentials_and_keeps_logs_clean(self):
        archive = self.root / "release-inventory.json"
        self.write(
            archive,
            {**self.inventory, "publication_mode": "private-rehearsal"},
        )
        args = [
            "--host",
            "dashboard.example.org",
            "--certificate-file",
            str(self.certificate),
            "--key-file",
            str(self.key),
            "--non-interactive",
        ]
        missing = self.invoke("private", args)
        self.assertEqual(missing[0], 1)
        self.assertIn("Private images require", missing[3])
        auth = base64.b64encode(b"robot:pull-secret-fixture").decode()
        auth_file = self.root / "docker.json"
        self.write(
            auth_file,
            {
                "auths": {
                    "registry.example.org": {"auth": auth},
                    "other.example.org": {"auth": "different"},
                }
            },
        )
        accepted = self.invoke(
            "private", [*args, "--registry-auth", str(auth_file)]
        )
        self.assertEqual(accepted[:2], (0, 0), accepted[3])
        self.assertNotIn(auth, "".join(accepted[2:]))
        self.assertNotIn("pull-secret-fixture", "".join(accepted[2:]))
        self.assertEqual(
            self.deploy.call_args.args[-1],
            {"auths": {"registry.example.org": {"auth": auth}}},
        )

    def test_non_interactive_cameras_keep_their_ids_on_retry(self):
        password = "fixture-camera-secret"
        cameras_file = self.root / "cameras.json"
        self.write(
            cameras_file,
            [
                {
                    "name": "Entrance",
                    "host": "192.168.0.90",
                    "username": "operator",
                    "password": password,
                    "certificate": "create",
                },
                {
                    "name": "Lobby",
                    "host": "192.168.0.91",
                    "username": "operator",
                    "password": password,
                },
            ],
        )
        cameras_file.chmod(0o600)
        flags = [
            "--target",
            "host",
            "--skip-demo",
            "--host",
            "dashboard.example.org",
            "--certificate-file",
            str(self.certificate),
            "--key-file",
            str(self.key),
            "--non-interactive",
            "--cameras",
            str(cameras_file),
        ]
        statuses = {"Entrance": "verified", "Lobby": "unreachable"}
        with patch.object(
            setup.cameras, "prepare", return_value=(None, statuses)
        ):
            first = self.invoke("live", flags)
            config = self.deploy.call_args.args[1]
            second = self.invoke("live", flags)
        self.assertEqual(first[0], 0, first[3])
        self.assertEqual(second[0], 0, second[3])
        self.assertEqual(
            config["cameras"], self.deploy.call_args.args[1]["cameras"]
        )
        self.assertEqual(
            [camera["name"] for camera in config["cameras"]],
            ["Entrance", "Lobby"],
        )
        self.assertTrue(
            all("certificate" not in camera for camera in config["cameras"])
        )
        self.assertTrue(config["camera_ca_file"].endswith(".camera-ca.pem"))
        install.validate(config)
        self.assertIn("Cameras: Entrance, Lobby", first[2])
        self.assertIn("Lobby (192.168.0.91): HTTPS unreachable", first[2])
        self.assertNotIn(password, "".join(first[2:] + second[2:]))
        saved, _ = setup.cameras.files(self.root / "live.json")
        self.assertEqual(saved.stat().st_mode & 0o077, 0)

    def test_vm_refuses_more_video_than_its_disk_holds(self):
        def cameras_file(count):
            path = self.root / f"cameras-{count}.json"
            self.write(
                path,
                [
                    {
                        "name": f"Camera {index}",
                        "host": f"192.168.0.{90 + index}",
                        "username": "operator",
                        "password": "fixture-camera-secret",
                    }
                    for index in range(count)
                ],
            )
            path.chmod(0o600)
            return str(path)

        flags = [
            "--target",
            "vm",
            "--vm-dir",
            str(self.root / "vm"),
            "--non-interactive",
        ]
        with patch.object(setup.cameras, "prepare", return_value=(None, {})):
            refused = self.invoke(
                "two-24h", [*flags, "--cameras", cameras_file(2)]
            )
            short = self.invoke(
                "two-20m",
                [
                    *flags,
                    "--cameras",
                    cameras_file(2),
                    "--video-retention",
                    "20m",
                ],
            )
            single = self.invoke(
                "one-24h", [*flags, "--cameras", cameras_file(1)]
            )
        self.assertEqual(refused[0], 1)
        self.assertIn("2 cameras need 98 GiB", refused[3])
        self.assertIn("--video-retention 20m", refused[3])
        self.assertFalse(
            setup.cameras.files(self.root / "two-24h.json")[0].exists()
        )
        self.assertEqual(short[0], 0, short[3])
        four = {
            **install.read_json(
                install.SCRIPT_DIR / "customer-config.example.json"
            ),
            "video_retention": "20m",
            "cameras": [
                {"camera_id": f"00000000-0000-0000-0000-00000000000{n}"}
                for n in range(4)
            ],
        }
        volumes = resources.video_service(four)["spec"]["template"]["spec"][
            "volumes"
        ]
        # 20 minutes at 4 Mbit/s is about 0.6 GB for each camera.
        self.assertEqual(volumes[0]["emptyDir"]["sizeLimit"], "8Gi")
        self.assertEqual(single[0], 0, single[3])
        self.assertEqual(self.vm.call_count, 2)

    def test_vm_setup_transfers_cameras_and_their_ca(self):
        cafile = self.root / "live.json.camera-ca.pem"
        cafile.write_text("fixture CA\n")
        live = setup.cameras.resolve(
            [
                {
                    "name": "Entrance",
                    "host": "192.168.0.90",
                    "username": "operator",
                    "password": "fixture-camera-secret",
                    "certificate": "create",
                }
            ],
            [],
        )
        args = Namespace(
            vm_dir=self.root / "vm",
            ssh_port=2222,
            https_port=8443,
            images="published",
            timeout=600,
            request_timeout=120,
            video_retention=None,
            image_bundle=None,
            non_interactive=True,
            skip_demo=True,
            live_cameras=live,
            camera_ca=cafile,
        )
        with (
            patch.object(setup.vm, "vm_directory"),
            patch.object(setup.vm, "prepare"),
            patch.object(setup.vm, "up"),
            patch.object(
                setup.vm,
                "localhost_certificate",
                return_value=(Path("localhost.crt"), Path("localhost.key")),
            ),
            patch.object(setup.vm, "ssh_command", return_value=["ssh"]),
            patch.object(setup.vm, "run") as run,
            patch.object(setup.vm, "transfer") as transfer,
            patch.object(install, "check_dashboard_access"),
            redirect_stdout(io.StringIO()),
        ):
            (self.root / "vm").mkdir()
            self.real_vm(args, {"files_sha256": {}}, {"target": "vm"}, None)
        self.assertIn(
            (cafile, "analytics-inputs/camera-ca.pem"),
            [call.args[2:4] for call in transfer.call_args_list],
        )
        sent = next(
            call
            for call in run.call_args_list
            if "cameras.json" in call.args[0][-1]
        )
        self.assertEqual(
            json.loads(sent.kwargs["input"])[0]["camera_id"],
            live[0]["camera_id"],
        )
        self.assertNotIn("fixture-camera-secret", sent.args[0][-1])
        self.assertIn(
            "--cameras ../analytics-inputs/cameras.json",
            run.call_args_list[-1].args[0][-1],
        )

    def test_internal_staging_vm_prompts_for_registry_credentials(self):
        self.write(
            self.root / "release-inventory.json",
            {**self.inventory, "publication_mode": "private-staging"},
        )
        token = "fixture-pull-token"
        with patch.object(setup.getpass, "getpass", return_value=token) as ask:
            result = self.invoke(
                "staging",
                ["--target", "vm", "--vm-dir", str(self.root / "vm")],
                ["", "robot", "", ""],
            )
        self.assertEqual(result[:2], (0, 4), result[3])
        ask.assert_called_once()
        auth = base64.b64encode(f"robot:{token}".encode()).decode()
        self.assertEqual(
            self.vm.call_args.args[-1],
            {"auths": {"registry.example.org": {"auth": auth}}},
        )
        self.assertNotIn(token, "".join(result[2:]))

    def test_bundle_retry_ignores_cached_registry_credentials(self):
        bundle, _ = self.artifacts()
        flags = [
            "--target",
            "host",
            "--host",
            "dashboard.example.org",
            "--certificate-file",
            str(self.certificate),
            "--key-file",
            str(self.key),
        ]
        self.write(
            self.root / "release-inventory.json",
            {**self.inventory, "publication_mode": "private-rehearsal"},
        )
        self.deploy.side_effect = RuntimeError("IngressClass missing")
        with patch.object(setup.getpass, "getpass", return_value="token"):
            result = self.invoke("retry", flags, ["", "robot", "", ""])
        self.assertIn("IngressClass missing", result[3])
        config = self.root / "retry.json"
        _, cached_auth, _ = setup.setup_files(config)
        self.assertTrue(cached_auth.is_file())
        self.assertFalse(config.exists())

        flags += ["--non-interactive", "--images", "build"]
        flags += ["--image-bundle", bundle]
        self.deploy.reset_mock(side_effect=True)
        result = self.invoke("retry", flags)
        self.assertEqual(result[0], 0, result[3])
        self.assertIsNone(self.deploy.call_args.args[-1])
        self.assertNotIn("image_pull_secret", self.deploy.call_args.args[1])

        for flag, value, message in (
            ("--registry-auth", str(cached_auth), "without registry"),
            ("--image-pull-secret", "existing", "creates its own pull"),
            ("--tls-secret", "existing", "creates its own pull"),
        ):
            with self.subTest(flag=flag):
                result = self.invoke("retry", [*flags, flag, value])
                self.assertIn(message, result[3])
        self.deploy.assert_called_once()

    def test_vm_browser_trust_requires_interactive_macos_consent(self):
        expected_command = [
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
            str(self.certificate),
        ]
        for system, interactive, answer, denied in (
            ("Darwin", True, "yes", False),
            ("Darwin", True, "yes", True),
            ("Darwin", True, "", False),
            ("Darwin", False, "yes", False),
            ("Linux", True, "yes", False),
        ):
            with self.subTest(
                system=system,
                interactive=interactive,
                answer=answer,
                denied=denied,
            ):
                self.run.reset_mock()
                self.run.side_effect = (
                    subprocess.CalledProcessError(1, expected_command)
                    if denied
                    else None
                )
                output, errors = io.StringIO(), io.StringIO()
                with (
                    patch.object(
                        setup.platform, "system", return_value=system
                    ),
                    patch("builtins.input", return_value=answer) as prompt,
                    redirect_stdout(output),
                    redirect_stderr(errors),
                ):
                    setup.vm_browser_trust(
                        self.certificate, interactive=interactive
                    )
                prompted = system == "Darwin" and interactive
                self.assertEqual(prompt.call_count, int(prompted))
                if prompted and answer == "yes":
                    self.run.assert_called_once_with(
                        expected_command, check=True
                    )
                else:
                    self.run.assert_not_called()
                if prompted and answer == "yes" and not denied:
                    self.assertIn("VM certificate trusted", output.getvalue())
                else:
                    self.assertIn(str(self.certificate), output.getvalue())
                self.assertEqual(bool(errors.getvalue()), denied)

    def test_vm_resume_uses_the_saved_directory_and_ports(self):
        directory = self.root / "custom-vm"
        flags = [
            "--target",
            "vm",
            "--vm-dir",
            str(directory),
            "--https-port",
            "9443",
        ]
        first = self.invoke("vm-resume", [*flags, "--non-interactive"])
        second = self.invoke("vm-resume", ["--non-interactive"])
        self.assertEqual(first[:2], (0, 0), first[3])
        self.assertEqual(second, first)
        self.assertEqual(
            self.vm.call_args.args[0].vm_dir.resolve(), directory.resolve()
        )

    def test_changed_route_stops_before_deploy(self):
        self.invoke("route", ["--target", "vm", "--non-interactive"])
        result = self.invoke(
            "route",
            [
                "--target",
                "vm",
                "--non-interactive",
                "--https-port",
                "9443",
            ],
        )
        self.assertIn("differ from the saved installation", result[3])
        self.vm.assert_called_once()

    def test_host_bootstraps_before_installing_pull_secret(self):
        config = install.new_config(None)
        args = Namespace(
            target="host",
            timeout=600,
            config=self.root / "host.json",
            non_interactive=True,
            image_bundle=None,
            image_pull_secret=None,
        )
        cluster = Mock(config=config)
        with (
            patch.object(setup, "local_cluster", return_value=cluster),
            patch.object(setup, "cluster_uid", return_value="fixture-cluster"),
            patch.object(setup, "local_ca", return_value="fixture-ca"),
            patch.object(install, "deploy") as apply,
        ):
            calls = Mock()
            calls.attach_mock(self.run, "bootstrap")
            calls.attach_mock(apply, "deploy")
            self.real_deploy(
                args, config, {}, {"auths": {"registry.example.org": {}}}
            )
        self.assertEqual(
            [call[0] for call in calls.mock_calls],
            ["bootstrap", "deploy"],
        )
        self.assertIn("bootstrap-host", self.run.call_args.args[0])
        self.assertIsNotNone(apply.call_args.kwargs["registry_auth"])

    def test_saved_config_refuses_a_repointed_context(self):
        config = install.new_config(None)
        args = Namespace(
            target=setup.GUEST,
            context="my-context",
            timeout=600,
            request_timeout=120,
            config=self.root / "cluster.json",
            non_interactive=True,
            image_bundle=None,
            image_pull_secret=None,
        )
        self.write(
            args.config, {**config, "setup_identity": {"cluster_uid": "old"}}
        )
        config = install.read_json(args.config)
        with (
            patch.object(install, "Cluster") as cluster,
            patch.object(setup, "cluster_uid", return_value="new"),
        ):
            with self.assertRaisesRegex(RuntimeError, "saved installation"):
                self.real_deploy(args, config, {}, None)
        cluster.return_value.owned_namespace.assert_not_called()
        cluster.return_value.apply.assert_not_called()

    def test_bundle_is_not_imported_when_preflight_fails(self):
        bundle, _ = self.artifacts()
        flags = self.guest_flags("--images", "build", "--image-bundle", bundle)
        self.deploy.side_effect = self.real_deploy
        for check in ("IngressClass", "namespace ownership", "TLS"):
            with self.subTest(check=check):
                cluster = Mock()
                cluster.owned_namespace.return_value = False

                def new_cluster(config, *args):
                    cluster.config = config
                    return cluster

                error = RuntimeError(f"Failed {check} check")
                if check == "IngressClass":
                    cluster.run.side_effect = error
                elif check == "namespace ownership":
                    cluster.owned_namespace.side_effect = error
                with (
                    patch.object(install, "Cluster", side_effect=new_cluster),
                    patch.object(setup, "cluster_uid", return_value="fixture"),
                    patch.object(
                        setup, "match_local_cluster", return_value=cluster
                    ),
                    patch.object(
                        install, "validate_endpoint_certificate"
                    ) as tls,
                    patch.object(install, "import_bundle") as importer,
                ):
                    if check == "TLS":
                        tls.side_effect = error
                    result = self.invoke(
                        "preflight", flags, command="vm-guest-setup"
                    )
                    self.assertIn(str(error), result[3])
                    importer.assert_not_called()
                self.assertFalse((self.root / "preflight.json").exists())
                cluster.apply.assert_not_called()

    def test_multi_node_bundle_leaves_no_state(self):
        bundle, _ = self.artifacts()
        flags = self.guest_flags("--images", "build", "--image-bundle", bundle)
        cluster = Mock()
        cluster.run.return_value.stdout = '{"items": [{}, {}]}'

        def deploy_with_preflight(cluster, *, load_bundle, **kwargs):
            if load_bundle is not None:
                load_bundle()

        with (
            patch.object(install, "Cluster", return_value=cluster),
            patch.object(setup, "cluster_uid", return_value="fixture"),
            patch.object(setup, "match_local_cluster", return_value=cluster),
            patch.object(
                install, "deploy", side_effect=deploy_with_preflight
            ) as deploy,
        ):
            cluster.config = {"architecture": "amd64"}
            self.deploy.side_effect = self.real_deploy
            result = self.invoke("retry", flags, command="vm-guest-setup")
            self.assertIn("one K3s node", result[3])
            self.assertFalse((self.root / "retry.json").exists())
            self.assertFalse((self.root / "retry.json.setup.json").exists())
            cluster.owned_namespace.assert_not_called()
            deploy.assert_called_once()

    def test_resume_uses_renewed_certificate_and_checks_saved_digests(self):
        bundle, _ = self.artifacts()
        flags = [
            "--target",
            "host",
            "--images",
            "build",
            "--image-bundle",
            bundle,
            "--host",
            "dashboard.example.org",
            "--certificate-file",
            str(self.certificate),
            "--key-file",
            str(self.key),
            "--non-interactive",
        ]
        result = self.invoke("renewed", flags)
        self.assertEqual(result[0], 0, result[3])
        _, config, identity, _ = self.deploy.call_args.args
        path = self.root / "renewed.json"
        config["setup_identity"] = {
            **identity,
            "endpoint": config["endpoint"].copy(),
            "cluster_uid": "fixture",
        }
        self.write(path, config)
        replacement = self.root / "replacement.crt"
        replacement.touch()
        install.configure_endpoint(
            path, config, {"certificate_file": str(replacement)}
        )

        result = self.invoke("renewed", ["--non-interactive"])
        self.assertEqual(result[0], 0, result[3])
        self.assertEqual(
            self.deploy.call_args.args[1]["endpoint"]["certificate_file"],
            str(replacement),
        )
        self.artifacts(digest="f")
        result = self.invoke("renewed", ["--non-interactive"])
        self.assertIn(
            "Image references differ from the saved installation", result[3]
        )

    def test_bootstrap_retries_service_that_failed_before_writing_ca(self):
        def host_path(name):
            return self.root / str(name).lstrip("/")

        marker = host_path("/etc/rancher/company2-bootstrap-ca")
        marker.parent.mkdir(parents=True)
        ca = host_path("/var/lib/rancher/k3s/server/tls/server-ca.crt")
        host_path("/run/lock").mkdir(parents=True)
        marker.with_suffix(".yaml").write_text("{}\n")

        service_exists = False

        def command(args, **kwargs):
            nonlocal service_exists
            if args[:2] == ["systemctl", "show"]:
                if args[-1] == "k3s" and service_exists:
                    return Mock(stdout="loaded")
                return Mock(stdout="not-found")
            if args[:2] == ["systemctl", "cat"]:
                return Mock(stdout=str(marker.with_suffix(".yaml")))
            if args[0] == "sh" and not service_exists:
                service_exists = True
                raise install.subprocess.CalledProcessError(1, args)
            if args == ["systemctl", "start", "k3s"]:
                ca.parent.mkdir(parents=True)
                ca.write_bytes(b"fixture-ca")

        with (
            patch.object(install, "Path", side_effect=host_path),
            patch.object(install.os, "geteuid", return_value=0),
            patch.object(
                install.shutil, "which", side_effect={"k3s": "/bin/k3s"}.get
            ),
            patch.object(
                install.subprocess,
                "check_output",
                return_value=install.K3S_VERSION,
            ),
            patch.dict(os.environ),
        ):
            self.run.side_effect = command
            with self.assertRaisesRegex(
                RuntimeError, "fresh or installer-owned"
            ):
                install.bootstrap_host(600)
            pending = marker.with_suffix(".pending")
            pending.touch()
            ca.parent.mkdir(parents=True)
            with self.assertRaisesRegex(
                RuntimeError, "fresh or installer-owned"
            ):
                install.bootstrap_host(600)
            shutil.rmtree(host_path("/var/lib/rancher/k3s"))
            with self.assertRaises(install.subprocess.CalledProcessError):
                install.bootstrap_host(600)
            self.assertFalse(marker.exists())
            self.assertFalse(ca.exists())
            install.bootstrap_host(600)
        self.assertEqual(
            marker.read_text(), hashlib.sha256(b"fixture-ca").hexdigest()
        )
        self.assertFalse(pending.exists())

    def test_port_is_used_for_https_host_header(self):
        config = {
            "endpoint": {
                "host": "localhost",
                "https_port": 8443,
                "login": "disabled",
            }
        }
        with patch.object(install, "HTTPSConnection") as https:
            https.return_value.getresponse.return_value = Mock(
                status=200,
                read=Mock(return_value=b'{"service":"part3","status":"ok"}'),
            )
            install.check_dashboard_access(config, 8443)
            https.return_value.request.assert_called_once_with(
                "GET", "/api/health", headers={"Host": "localhost:8443"}
            )

    def host_flags(self):
        return [
            "--target",
            "host",
            "--images",
            "published",
            "--host",
            "dashboard.example.org",
            "--certificate-file",
            str(self.certificate),
            "--key-file",
            str(self.key),
        ]

    def test_host_setup_runs_the_demo_after_deploy_unless_skipped(self):
        calls = Mock()
        calls.attach_mock(self.deploy, "deploy")
        calls.attach_mock(self.smoke, "demo")
        for name, flags, answers in (
            ("automation", [*self.host_flags(), "--non-interactive"], ()),
            # No live camera, then Proceed.
            ("interactive", self.host_flags(), ("", "")),
        ):
            with self.subTest(name):
                calls.reset_mock()
                status, _, _, errors = self.invoke(name, flags, answers)
                self.assertEqual(status, 0, errors)
                self.assertEqual(
                    [call[0] for call in calls.mock_calls],
                    ["deploy", "demo"],
                )
                self.smoke.assert_called_once_with(self.deploy.return_value)
        self.smoke.reset_mock()
        status, _, _, errors = self.invoke(
            "skipped", [*self.host_flags(), "--non-interactive", "--skip-demo"]
        )
        self.assertEqual(status, 0, errors)
        self.smoke.assert_not_called()

    def test_vm_guest_setup_leaves_the_demo_to_the_vm_host(self):
        # The VM host runs replay --smoke-test after the guest deploys.
        patch.object(setup.os, "geteuid", return_value=1000).start()
        status, _, _, errors = self.invoke(
            "guest",
            self.guest_flags("--images", "published"),
            command="vm-guest-setup",
        )
        self.assertEqual(status, 0, errors)
        self.deploy.assert_called_once()
        self.smoke.assert_not_called()

    def test_vm_runs_the_demo_in_the_guest_after_browser_trust(self):
        directory = self.root / "vm"
        directory.mkdir()
        for skip in (False, True):
            with self.subTest(skip=skip):
                calls = Mock()
                certificate = directory / "localhost.crt"
                with (
                    patch.object(setup.vm, "vm_directory"),
                    patch.object(setup.vm, "prepare"),
                    patch.object(setup.vm, "up"),
                    patch.object(
                        setup.vm,
                        "localhost_certificate",
                        return_value=(
                            certificate,
                            directory / "localhost.key",
                        ),
                    ),
                    patch.object(
                        setup.vm, "ssh_command", return_value=["ssh"]
                    ),
                    patch.object(setup.vm, "transfer"),
                    patch.object(setup.vm, "run", calls.guest),
                    patch.object(install, "check_dashboard_access"),
                    patch.object(setup, "vm_browser_trust", calls.trust),
                    redirect_stdout(io.StringIO()),
                ):
                    self.real_vm(
                        Namespace(
                            vm_dir=directory,
                            ssh_port=2222,
                            https_port=8443,
                            images="published",
                            timeout=600,
                            request_timeout=120,
                            video_retention=None,
                            image_bundle=None,
                            non_interactive=True,
                            skip_demo=skip,
                            live_cameras=None,
                            camera_ca=None,
                        ),
                        {"files_sha256": {}},
                        {},
                        None,
                    )
                steps = [
                    "demo" if "--smoke-test" in str(call) else name
                    for name, *call in calls.mock_calls
                ]
                self.assertEqual(steps.count("demo"), int(not skip))
                self.assertEqual(
                    steps[-2:],
                    ["trust", "demo"] if not skip else ["guest", "trust"],
                )
                if not skip:
                    self.assertIn(
                        'cd analytics-release && KUBECONFIG="$HOME/.kube/'
                        'config" python3 scripts/customer_install.py replay '
                        "--smoke-test",
                        calls.guest.call_args.args[0][-1],
                    )

    def demo_cluster(self, cameras=()):
        config = install.new_config(None)
        config["cameras"] = list(cameras)
        # No earlier demo check left a pending removal.
        return Mock(config=config, run=Mock(return_value=Mock(stdout="")))

    def test_demo_data_is_removed_also_when_the_replay_or_check_fails(self):
        def matching(cluster, run_id, check, ready):
            check({})

        for replay, passed, message in (
            (matching, True, None),
            (matching, False, "did not match"),
            (RuntimeError("replay job failed"), None, "replay job failed"),
        ):
            with self.subTest(message=message):
                cluster = self.demo_cluster()
                with (
                    patch.object(install, "demo_ready"),
                    patch.object(install, "demo", side_effect=replay) as demo,
                    patch.object(
                        install, "demo_anomalies", return_value=passed
                    ),
                    patch.object(install, "remove_demo") as remove,
                    redirect_stdout(io.StringIO()),
                ):
                    if message:
                        with self.assertRaisesRegex(
                            RuntimeError, message
                        ) as failure:
                            self.real_smoke(cluster)
                        self.assertIn(
                            "installation is deployed", str(failure.exception)
                        )
                    else:
                        self.real_smoke(cluster)
                run_id = demo.call_args.args[1]
                remove.assert_called_once()
                self.assertEqual(remove.call_args.args[:2], (cluster, run_id))

    def test_demo_is_skipped_once_a_live_camera_is_configured(self):
        with (
            patch.object(install, "demo") as demo,
            patch.object(install, "remove_demo") as remove,
            redirect_stdout(io.StringIO()) as output,
        ):
            self.real_smoke(self.demo_cluster([{"name": "entrance"}]))
        demo.assert_not_called()
        remove.assert_not_called()
        self.assertIn("skipped", output.getvalue())

    def test_refused_demo_removes_nothing(self):
        cluster = self.demo_cluster()
        with (
            patch.object(
                install,
                "demo_ready",
                side_effect=RuntimeError("Live ingestion is deployed."),
            ),
            patch.object(install, "demo") as demo,
            patch.object(install, "remove_demo") as remove,
            self.assertRaisesRegex(RuntimeError, "Live ingestion"),
        ):
            self.real_smoke(cluster)
        demo.assert_not_called()
        remove.assert_not_called()
        cluster.apply.assert_not_called()

    def test_an_earlier_run_is_removed_first_and_kept_until_removed(self):
        earlier = {
            "run_id": "run-0",
            "since": "2026-12-07T10:00:00+00:00",
            "until": "2026-12-07T10:10:00+00:00",
        }
        for fails in (False, True):
            with self.subTest(removal_fails=fails):
                cluster = self.demo_cluster()
                cluster.run.return_value = Mock(
                    stdout=json.dumps({"data": earlier})
                )
                calls = Mock()
                cluster.apply = calls.apply
                removals = [None, RuntimeError("Job demo-remove failed.")]
                with (
                    patch.object(install, "demo_ready", calls.ready),
                    patch.object(install, "demo", calls.demo),
                    patch.object(
                        install,
                        "remove_demo",
                        Mock(side_effect=removals if fails else None),
                    ) as remove,
                    redirect_stdout(io.StringIO()),
                ):
                    if fails:
                        with self.assertRaisesRegex(
                            RuntimeError, "next setup or replay --smoke-test"
                        ):
                            self.real_smoke(cluster)
                    else:
                        self.real_smoke(cluster)
                self.assertEqual(
                    remove.call_args_list[0].args[1:],
                    tuple(
                        install.datetime.fromisoformat(earlier[key])
                        if key != "run_id"
                        else earlier[key]
                        for key in ("run_id", "since", "until")
                    ),
                )
                run_id = calls.demo.call_args.args[1]
                self.assertEqual(remove.call_args_list[1].args[1], run_id)
                # Recorded before the replay, its end before removal.
                self.assertEqual(
                    [name for name, *_ in calls.mock_calls][:4],
                    ["ready", "apply", "demo", "apply"],
                )
                recorded = calls.apply.call_args_list[-1].args[0]
                self.assertEqual(recorded["metadata"]["name"], "demo-pending")
                self.assertEqual(recorded["data"]["run_id"], run_id)
                self.assertIn("until", recorded["data"])
                deletes = [
                    call.args
                    for call in cluster.run.call_args_list
                    if call.args[0] == "delete"
                ]
                self.assertEqual(
                    deletes,
                    [("delete", "configmap", "demo-pending")] * (2 - fails),
                )

    def test_demo_baselines_run_with_all_day_operating_hours(self):
        for enabled in (True, False):
            with self.subTest(enabled=enabled):
                cluster = self.demo_cluster()
                install.baseline_mode(cluster, enabled)
                env = {
                    v["name"]: v.get("value")
                    for v in cluster.apply.call_args.args[0]["spec"][
                        "template"
                    ]["spec"]["containers"][0]["env"]
                }
                self.assertEqual(
                    env["DEMO_BASELINE_STUBS"], str(enabled).lower()
                )
                self.assertEqual(
                    env.get("OPERATING_HOURS"),
                    "00:00-23:59" if enabled else None,
                )

    def test_demo_check_reads_its_result_from_the_job_log(self):
        repository = Path(__file__).resolve().parents[2]
        report = {"replay_start": "2026-12-07T10:00:00Z"}
        for logs, passed in (
            ('noise\nDEMO_CHECK={"passed": true, "mismatches": []}\n', True),
            ('DEMO_CHECK={"passed": false, "mismatches": [{"x": 1}]}', False),
            ("Traceback: no result", False),
        ):
            with self.subTest(logs=logs):
                cluster = self.demo_cluster()
                cluster.run.return_value = Mock(stdout=logs)
                output = self.root / "replay-check"
                with (
                    patch.object(install, "ROOT", repository),
                    patch.object(
                        install, "SCRIPT_DIR", repository / "scripts"
                    ),
                    redirect_stdout(io.StringIO()),
                ):
                    self.assertEqual(
                        install.demo_anomalies(cluster, report, output),
                        passed,
                    )
                job = cluster.replace_job.call_args.args[0]
                self.assertEqual(job["metadata"]["name"], "demo-check")
                url = job["spec"]["template"]["spec"]["containers"][0][
                    "command"
                ][-1]
                self.assertTrue(
                    url.startswith("http://part3:8000/anomalies?limit=500")
                )
                self.assertIn(cluster.config["camera_id"], url)
                saved = install.read_json(output / "mismatches.json")
                self.assertEqual(saved["passed"], passed)
                self.assertIn(
                    "report.json", cluster.apply.call_args.args[0]["data"]
                )

    def test_demo_removal_targets_only_this_run(self):
        repository = Path(__file__).resolve().parents[2]
        expected = install.read_json(repository / "demo/expectations.json")
        since = install.datetime(2026, 12, 7, tzinfo=install.timezone.utc)
        until = since + install.timedelta(minutes=10)
        for zones, restarts in (("0", False), ("1", True)):
            with self.subTest(zones=zones):
                cluster = self.demo_cluster()
                cluster.run.return_value = Mock(
                    stdout=f"removed_zones={zones}\n"
                )
                camera = cluster.config["camera_id"]
                with (
                    patch.object(install, "ROOT", repository),
                    patch.object(
                        install, "SCRIPT_DIR", repository / "scripts"
                    ),
                ):
                    install.remove_demo(cluster, "run-1", since, until)
                influx, postgres = (
                    call.args[0]["spec"]["template"]["spec"]["containers"][0]
                    for call in cluster.replace_job.call_args_list
                )
                self.assertEqual(
                    [
                        call.args[0]["metadata"]["name"]
                        for call in cluster.replace_job.call_args_list
                    ],
                    ["demo-remove-influx", "demo-remove"],
                )
                self.assertNotIn("exec", str(cluster.run.call_args_list))
                self.assertEqual(
                    influx["command"][4:6],
                    [
                        (since - install.timedelta(hours=1)).isoformat(),
                        until.isoformat(),
                    ],
                )
                predicates = influx["command"][6:]
                self.assertEqual(
                    len(predicates), 1 + 2 * len(expected["tracks"])
                )
                self.assertTrue(
                    all(
                        p.startswith(f'camera_id="{camera}" AND ')
                        for p in predicates
                    )
                )
                self.assertIn(
                    f'camera_id="{camera}" AND track_id="run-1-human-34"',
                    predicates,
                )
                self.assertIn(
                    f'camera_id="{camera}" AND '
                    'object_track_id="run-1-human-34"',
                    predicates,
                )
                self.assertEqual(
                    postgres["command"][-6:],
                    [
                        f"--set=camera_id={camera}",
                        "--set=run_id=run-1",
                        f"--set=since={since.isoformat()}",
                        f"--set=until={until.isoformat()}",
                        "--set=zone_name=Demo zone",
                        "--file=/demo-remove/demo-remove.sql",
                    ],
                )
                sql = cluster.apply.call_args.args[0]["data"]
                self.assertEqual(
                    sql["demo-remove.sql"],
                    (repository / "scripts/demo-remove.sql").read_text(),
                )
                self.assertEqual(
                    [call.args for call in cluster.run.call_args_list[1:]],
                    [("rollout", "restart", "deployment/part1")]
                    if restarts
                    else [],
                )


if __name__ == "__main__":
    unittest.main()
