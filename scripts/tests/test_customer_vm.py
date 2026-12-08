"""Offline VM-helper tests: no download, VM boot or host install."""

from contextlib import redirect_stderr, redirect_stdout
from argparse import Namespace
import io
import json
from itertools import count
from pathlib import Path
import stat
import subprocess
import os
import sys
import tempfile
import time
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import customer_install as install  # noqa: E402
import customer_setup as setup  # noqa: E402
import customer_vm as vm  # noqa: E402

REAL_RUN = subprocess.run


class VMCertificateTests(unittest.TestCase):
    def test_expired_localhost_certificate_is_replaced_and_reused(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder)
            cert, key = vm.localhost_certificate(directory)
            expired = cert.read_bytes()
            with (
                patch.object(
                    install.time,
                    "time",
                    return_value=time.time() + 366 * 86400,
                ),
                redirect_stdout(io.StringIO()) as output,
            ):
                self.assertEqual(
                    vm.localhost_certificate(directory), (cert, key)
                )
            self.assertIn(f"trust {cert} for localhost", output.getvalue())
            valid = cert.read_bytes()
            self.assertNotEqual(expired, valid)
            self.assertEqual(stat.S_IMODE(key.stat().st_mode), 0o600)
            vm.localhost_certificate(directory)
            self.assertEqual(cert.read_bytes(), valid)


class ReadinessShellTests(unittest.TestCase):
    def test_resources_can_appear_after_several_empty_api_responses(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            kubectl = root / "kubectl"
            kubectl.write_text(
                "#!"
                + sys.executable
                + "\n"
                + """
import json, os, sys
from pathlib import Path
root = Path(os.environ["VM_TEST_DIR"])
args = sys.argv[1:]
with (root / "calls").open("a") as stream:
    stream.write(" ".join(args) + "\\n")
if args[0] == "get":
    key = args[1] + ("-" + args[2] if args[1] in ("deployment", "job") else "")
    path = root / key
    attempts = int(path.read_text()) + 1 if path.exists() else 1
    path.write_text(str(attempts))
    if attempts >= 3:
        print(key + "/fixture")
elif args[0] not in ("wait", "rollout"):
    sys.exit(9)
"""
            )
            kubectl.chmod(0o700)
            sleeper = root / "sleep"
            sleeper.write_text("#!/bin/sh\nexit 0\n")
            sleeper.chmod(0o700)
            environment = {
                **os.environ,
                "VM_TEST_DIR": folder,
                "PATH": folder + os.pathsep + os.environ["PATH"],
            }
            result = REAL_RUN(
                ["/bin/bash", "-s"],
                input="set -euo pipefail\n" + vm.readiness(30, ingress=True),
                text=True,
                capture_output=True,
                env=environment,
                timeout=20,
                check=False,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            for name in (
                "node",
                "deployment-coredns",
                "deployment-local-path-provisioner",
                "job-helm-install-traefik-crd",
                "deployment-traefik",
            ):
                self.assertEqual((root / name).read_text(), "3")
            calls = (root / "calls").read_text().splitlines()
            self.assertTrue(all(c.startswith("get node") for c in calls[:3]))
            self.assertTrue(calls[3].startswith("wait --for=condition=Ready"))
            self.assertLess(
                calls.index(
                    "wait --for=condition=Complete "
                    "job/helm-install-traefik-crd -n kube-system --timeout=30s"
                ),
                calls.index(
                    "get deployment traefik -n kube-system -o name "
                    "--request-timeout=10s"
                ),
            )

    def test_resource_creation_timeout_does_not_report_ready(self):
        result = REAL_RUN(
            ["/bin/bash", "-s"],
            input="set -euo pipefail\n" + vm.readiness(0),
            text=True,
            capture_output=True,
            timeout=5,
            check=False,
        )
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(
            "Timed out waiting for Kubernetes resource", result.stderr
        )


class VMTests(unittest.TestCase):
    def setUp(self):
        self.process = patch("customer_vm.subprocess.run")
        self.runner = self.process.start()
        self.addCleanup(self.process.stop)
        self.launch = patch("customer_vm.subprocess.Popen")
        self.launcher = self.launch.start()
        self.addCleanup(self.launch.stop)

    def test_delete_requires_confirmation_and_a_stopped_matching_vm(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder).resolve()
            directory = root / "vm"
            config = root / "custom.json"
            state, auth, lock = setup.setup_files(config)
            vm.vm_directory(directory)
            disk = directory / "disk.qcow2"
            disk.touch()
            (directory / "setup.json").touch()
            release = root / "release-inventory.json"
            release.touch()
            supplied_auth = root / "external-auth.json"
            supplied_auth.touch()
            auth.touch()
            lock.touch()
            args = [
                "customer_vm.py",
                "delete",
                "--vm-dir",
                str(directory),
                "--config",
                str(config),
            ]
            with (
                redirect_stdout(io.StringIO()),
                redirect_stderr(io.StringIO()) as stderr,
                patch.object(sys, "argv", args),
                patch.object(vm, "running", return_value=True) as running,
            ):
                self.assertEqual(vm.main(), 1)
                self.assertIn("--confirm-delete", stderr.getvalue())
                args.append("--confirm-delete")
                self.assertEqual(vm.main(), 1)
                self.assertIn("original release folder", stderr.getvalue())
                state.write_text(
                    json.dumps({"target": "vm", "vm_dir": str(root)})
                )
                self.assertEqual(vm.main(), 1)
                self.assertIn("saved setup does not belong", stderr.getvalue())
                state.write_text(
                    json.dumps({"target": "vm", "vm_dir": str(directory)})
                )
                self.assertEqual(vm.main(), 1)
                self.assertIn("Stop the VM", stderr.getvalue())
                self.assertTrue(
                    all(path.exists() for path in (disk, state, auth))
                )
                running.return_value = False
                with setup.locked(directory / "setup.lock"):
                    self.assertEqual(vm.main(), 1)
                self.assertTrue(disk.exists())
                self.assertEqual(vm.main(), 0)
                self.assertEqual(vm.main(), 0)
            self.assertFalse(
                any(path.exists() for path in (directory, state, auth, lock))
            )
            self.assertTrue(release.exists())
            self.assertTrue(supplied_auth.exists())
            self.runner.assert_not_called()

    def test_macos_delete_removes_only_the_vm_certificate_before_disk(self):
        fingerprint = (
            "039058C6F2C0CB492C533B0A4D14EF77CC0F78ABCCCED5287D84A1A2011CFB81"
        )
        for outcome in ("absent", "denied", "removed"):
            with (
                self.subTest(outcome=outcome),
                tempfile.TemporaryDirectory() as folder,
            ):
                root = Path(folder).resolve()
                directory = root / "vm"
                vm.vm_directory(directory)
                certificate = directory / "localhost.crt"
                certificate.write_text(
                    "-----BEGIN CERTIFICATE-----\nAQID\n"
                    "-----END CERTIFICATE-----\n"
                )
                keychain = root / "Library/Keychains/login.keychain-db"
                keychain.parent.mkdir(parents=True)
                keychain.touch()
                find = [
                    "/usr/bin/security",
                    "find-certificate",
                    "-a",
                    "-Z",
                    "-c",
                    "localhost",
                    keychain,
                ]
                delete = [
                    "/usr/bin/security",
                    "delete-certificate",
                    "-t",
                    "-Z",
                    fingerprint,
                    keychain,
                ]

                def run(command, **_kwargs):
                    self.assertTrue(certificate.is_file())
                    if command == find:
                        listing = f"SHA-256 hash: {'A' * 64}\n"
                        if outcome != "absent":
                            listing += f"SHA-256 hash: {fingerprint}\n"
                        return subprocess.CompletedProcess(command, 0, listing)
                    self.assertEqual(command, delete)
                    if outcome == "denied":
                        raise subprocess.CalledProcessError(1, command)

                self.runner.reset_mock(side_effect=True)
                self.runner.side_effect = run
                with (
                    patch.object(
                        setup.platform, "system", return_value="Darwin"
                    ),
                    patch.object(setup.os, "geteuid", return_value=501),
                    patch.object(Path, "home", return_value=root),
                    patch.object(vm, "running", return_value=False),
                    redirect_stdout(io.StringIO()),
                ):
                    if outcome == "denied":
                        with self.assertRaises(subprocess.CalledProcessError):
                            setup.delete_vm(directory, root / "customer.json")
                    else:
                        setup.delete_vm(directory, root / "customer.json")
                self.assertEqual(directory.exists(), outcome == "denied")
                self.assertEqual(
                    self.runner.call_count, 1 if outcome == "absent" else 2
                )

    def test_copy_can_transfer_release_and_local_bundle_together(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder)
            (directory / "vm.json").write_text(json.dumps({"ssh_port": 2223}))
            package = directory / "release.tar.gz"
            images = directory / "custom-images.tar"
            package.touch()
            images.touch()
            with (
                patch.object(vm, "owns_vm_directory", return_value=True),
                patch.object(vm, "running", return_value=True),
                patch.object(
                    sys,
                    "argv",
                    [
                        "customer_vm.py",
                        "copy",
                        "--vm-dir",
                        str(directory),
                        "--package",
                        str(package),
                        "--image-bundle",
                        str(images),
                    ],
                ),
                redirect_stdout(io.StringIO()),
            ):
                self.assertEqual(vm.main(), 0)
            self.assertEqual(
                [call.args[0][-2:] for call in self.runner.call_args_list],
                [
                    [
                        str(package.resolve()),
                        "tester@127.0.0.1:candidate.tar.gz",
                    ],
                    [
                        str(images.resolve()),
                        "tester@127.0.0.1:customer-images.tar",
                    ],
                ],
            )

    def test_cloud_init_only_installs_prerequisites(self):
        config = vm.cloud_config("ssh-ed25519 fixture-key", "v1.34.1+k3s1")
        self.assertFalse(config["ssh_pwauth"])
        self.assertTrue(config["disable_root"])
        self.assertEqual(
            config["users"][0]["ssh_authorized_keys"],
            [
                "ssh-ed25519 fixture-key",
            ],
        )
        content = config["write_files"][0]["content"]
        self.assertIn("INSTALL_K3S_VERSION=v1.34.1+k3s1", content)
        self.assertNotIn("--disable=traefik", content)
        self.assertIn("kubectl get storageclass", content)
        self.assertNotIn("customer_install.py deploy", content)
        self.assertNotIn("gitlab", json.dumps(config))
        self.assertNotIn("PRIVATE KEY", json.dumps(config))

    def test_pinned_version_is_recorded_by_bootstrap(self):
        content = vm.bootstrap(None)
        self.assertIn("INSTALL_K3S_VERSION=" + vm.K3S_VERSION, content)
        self.assertIn("k3s --version", content)
        self.assertIn("prerequisites.txt", content)

    def test_repair_reuses_existing_k3s_instead_of_upgrading(self):
        content = vm.bootstrap(None)
        self.assertIn("command -v k3s", content)
        self.assertIn("Keeping existing K3s installation", content)
        self.assertIn("systemctl start k3s", content)
        self.assertNotIn("uninstall", content)

    def test_apple_silicon_uses_amd64_emulation_and_loopback_ssh(self):
        with (
            patch("customer_vm.platform.machine", return_value="arm64"),
            patch("customer_vm.platform.system", return_value="Darwin"),
        ):
            command = vm.qemu_command(
                Path("/tmp/test-vm"),
                {
                    "ssh_port": 2222,
                    "memory_mb": 8192,
                    "cpus": 4,
                },
            )
        self.assertEqual(command[0], "qemu-system-x86_64")
        self.assertIn("tcg,thread=multi", command)
        self.assertIn("user,id=net0,hostfwd=tcp:127.0.0.1:2222-:22", command)
        self.assertNotIn("0.0.0.0", " ".join(command))
        self.assertNotIn("virtfs", " ".join(command))

    def test_qemu_paths_escape_commas(self):
        command = vm.qemu_command(
            Path("/tmp/test,vm"),
            {
                "ssh_port": 2222,
                "memory_mb": 8192,
                "cpus": 4,
            },
        )
        self.assertTrue(any("test,,vm/disk.qcow2" in arg for arg in command))

    def test_ssh_uses_only_generated_identity_and_local_known_hosts(self):
        command = vm.ssh_command(Path("/tmp/test-vm"), {"ssh_port": 2222})
        self.assertIn("/tmp/test-vm/id_ed25519", command)
        self.assertIn("IdentitiesOnly=yes", command)
        self.assertIn("UserKnownHostsFile=/tmp/test-vm/known_hosts", command)
        self.assertNotIn("StrictHostKeyChecking=no", command)

    def test_live_pid_does_not_depend_on_responsive_monitor(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder)
            (directory / "qemu.pid").write_text("12345")
            with (
                patch("customer_vm.os.kill") as probe,
                patch("customer_vm.socket.socket") as monitor,
            ):
                self.assertTrue(vm.running(directory))
                probe.assert_called_once_with(12345, 0)
                monitor.assert_not_called()

    def test_legacy_vm_uses_socket_owner_without_monitor_connection(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder)
            (directory / "qmp.sock").touch()
            self.runner.return_value = subprocess.CompletedProcess(
                [], 0, "12345\n", ""
            )
            with (
                patch("customer_vm.shutil.which", return_value="/fake/lsof"),
                patch("customer_vm.socket.socket") as monitor,
            ):
                self.assertTrue(vm.running(directory))
                monitor.assert_not_called()

    def test_ssh_startup_timeouts_retry_without_restarting_existing_vm(self):
        self.runner.side_effect = [
            subprocess.TimeoutExpired(["ssh"], 30),
            subprocess.CompletedProcess([], 255, b"", b"banner timeout"),
            subprocess.CompletedProcess([], 0, b"", b""),
            subprocess.CompletedProcess([], 0, b"status: done", b""),
            subprocess.CompletedProcess(
                [], 0, b"fixture prerequisites\n", b""
            ),
        ]
        clock = count()
        with tempfile.TemporaryDirectory() as folder:
            with (
                patch("customer_vm.running", return_value=True),
                patch("customer_vm.time.sleep"),
                patch(
                    "customer_vm.time.monotonic",
                    side_effect=lambda: next(clock),
                ),
                redirect_stdout(io.StringIO()),
            ):
                vm.up(Path(folder), {"ssh_port": 2222}, 300)
            self.assertEqual(
                (Path(folder) / "prerequisites.txt").read_text(),
                "fixture prerequisites\n",
            )
        self.launcher.assert_not_called()
        ssh_probes = [
            call
            for call in self.runner.call_args_list
            if call.args[0][-1] == "true"
        ]
        self.assertEqual(len(ssh_probes), 3)

    def test_ssh_wait_warns_about_cross_architecture_emulation(self):
        for host, guest, message in (
            ("x86_64", "arm64", "arm64 emulation on amd64 can be slow."),
            ("aarch64", "amd64", "amd64 emulation on arm64 can be slow."),
            ("aarch64", "arm64", None),
            ("x86_64", "amd64", None),
        ):
            with (
                self.subTest(host=host, guest=guest),
                tempfile.TemporaryDirectory() as folder,
                patch.object(vm, "running", return_value=True),
                patch.object(vm.platform, "machine", return_value=host),
                redirect_stdout(io.StringIO()) as output,
            ):
                self.runner.return_value = subprocess.CompletedProcess(
                    [], 0, b"", b""
                )
                vm.up(
                    Path(folder),
                    {"ssh_port": 2222, "architecture": guest},
                    300,
                )
                expected = "Waiting for Ubuntu SSH."
                if message:
                    expected += " " + message
                self.assertEqual(output.getvalue().splitlines()[0], expected)

    def test_host_packages_are_not_installed_without_opt_in(self):
        with (
            patch("customer_vm.shutil.which", return_value=None),
            patch("customer_vm.platform.system", return_value="Darwin"),
        ):
            with self.assertRaisesRegex(RuntimeError, "Missing host tools"):
                vm.required_tools()
        self.runner.assert_not_called()

    def test_explicit_host_package_install_uses_documented_tools(self):
        # The first seven lookups detect missing tools, then brew
        # exists,
        # and the seven final lookups see the newly installed commands.
        with (
            patch(
                "customer_vm.shutil.which",
                side_effect=[None] * 7 + ["/fake/brew"] + ["/fake/tool"] * 7,
            ),
            patch("customer_vm.platform.system", return_value="Darwin"),
        ):
            vm.required_tools(install=True)
        self.runner.assert_called_once_with(
            ["brew", "install", "qemu", "xorriso"], check=True
        )

    def test_guided_vm_installs_only_missing_apt_tools(self):
        missing = {"rsync", "openssl"}

        def installed(command, **kwargs):
            if "install" in command:
                missing.clear()

        with (
            patch("customer_vm.platform.system", return_value="Linux"),
            patch(
                "customer_vm.shutil.which",
                side_effect=lambda name: (
                    None if name in missing else f"/bin/{name}"
                ),
            ),
        ):
            self.runner.side_effect = installed
            vm.required_tools(
                install=True, guided=True, privilege=("sudo", "-n")
            )
        self.assertEqual(
            [call.args[0] for call in self.runner.call_args_list],
            [
                ["sudo", "-n", "apt-get", "update"],
                ["sudo", "-n", "apt-get", "install", "-y", "rsync", "openssl"],
            ],
        )

    def test_vm_directory_does_not_adopt_existing_user_data(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder)
            (directory / "unrelated.txt").write_text("keep")
            with self.assertRaisesRegex(RuntimeError, "empty"):
                vm.vm_directory(directory)
            self.assertEqual((directory / "unrelated.txt").read_text(), "keep")

    def test_vm_directory_is_private_and_can_be_reused(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder) / "vm"
            vm.vm_directory(directory)
            self.assertEqual(stat.S_IMODE(directory.stat().st_mode), 0o700)
            vm.vm_directory(directory)

    def test_arm64_guest_uses_uefi_and_hvf_on_apple_silicon(self):
        with (
            patch("customer_vm.platform.machine", return_value="arm64"),
            patch("customer_vm.platform.system", return_value="Darwin"),
        ):
            command = vm.qemu_command(
                Path("/tmp/arm64-vm"),
                {
                    "architecture": "arm64",
                    "ssh_port": 2222,
                    "memory_mb": 8192,
                    "cpus": 4,
                },
            )
        self.assertEqual(
            command[:9],
            [
                "qemu-system-aarch64",
                "-machine",
                "virt",
                "-bios",
                "edk2-aarch64-code.fd",
                "-accel",
                "hvf",
                "-cpu",
                "host",
            ],
        )

    def test_existing_vm_directory_keeps_its_disk_and_remains_usable(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder)
            (directory / vm.LEGACY_VM_MARKER).touch()
            disk = directory / "disk.qcow2"
            disk.write_bytes(b"existing-vm-disk")
            self.assertTrue(vm.owns_vm_directory(directory))
            vm.vm_directory(directory)
            self.assertTrue((directory / vm.VM_MARKER).is_file())
            self.assertEqual(disk.read_bytes(), b"existing-vm-disk")

    def test_finalize_vm_settings_after_interrupted_disk_creation(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder)
            settings = {"k3s_version": vm.K3S_VERSION}
            pending = directory / "vm.pending"
            pending.write_text(json.dumps(settings))
            disk = directory / "disk.qcow2"
            disk.write_bytes(b"existing-vm-disk")
            (directory / "seed.iso").touch()
            self.assertEqual(
                vm.prepare(directory, Namespace(k3s_version=vm.K3S_VERSION)),
                settings,
            )
            self.assertFalse(pending.exists())
            with self.assertRaisesRegex(
                RuntimeError, "different architecture"
            ):
                vm.prepare(
                    directory,
                    Namespace(k3s_version=vm.K3S_VERSION),
                    architecture="arm64",
                )
            self.assertEqual(disk.read_bytes(), b"existing-vm-disk")
        self.runner.assert_not_called()

    def test_corrupted_base_image_is_rejected_before_disk_creation(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder)
            (directory / "noble-server-cloudimg-amd64.img").write_bytes(
                b"corrupted-image"
            )
            (directory / "image.sha256").write_text("0" * 64)
            with self.assertRaisesRegex(RuntimeError, "checksum mismatch"):
                vm.prepare(directory, Namespace(k3s_version=None))
        self.runner.assert_not_called()
        self.launcher.assert_not_called()

    def test_malformed_k3s_version_does_not_execute_any_command(self):
        with (
            patch.object(
                sys,
                "argv",
                ["customer_vm.py", "up", "--k3s-version", "bad; command"],
            ),
            redirect_stderr(io.StringIO()),
        ):
            self.assertEqual(vm.main(), 1)
        self.runner.assert_not_called()
        self.launcher.assert_not_called()

    def test_default_vm_directory_is_the_one_setup_uses(self):
        with (
            patch.object(sys, "argv", ["customer_vm.py", "status"]),
            patch.object(vm, "owns_vm_directory", return_value=False) as owns,
            redirect_stderr(io.StringIO()),
        ):
            self.assertEqual(vm.main(), 1)
        owns.assert_called_once_with(setup.VM_DIR.resolve())

    def test_checkpoint_refuses_running_vm(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder)
            (directory / ".customer-test-vm").touch()
            (directory / "vm.json").write_text("{}")
            with (
                patch.object(
                    sys,
                    "argv",
                    ["customer_vm.py", "checkpoint", "--vm-dir", folder],
                ),
                patch("customer_vm.running", return_value=True),
                redirect_stderr(io.StringIO()),
            ):
                self.assertEqual(vm.main(), 1)
        self.runner.assert_not_called()

    def test_checkpoint_uses_offline_snapshot_without_delete_or_restore(self):
        with tempfile.TemporaryDirectory() as folder:
            directory = Path(folder)
            (directory / ".customer-test-vm").touch()
            (directory / "vm.json").write_text("{}")
            with (
                patch.object(
                    sys,
                    "argv",
                    ["customer_vm.py", "checkpoint", "--vm-dir", folder],
                ),
                patch("customer_vm.running", return_value=False),
                redirect_stdout(io.StringIO()),
            ):
                self.assertEqual(vm.main(), 0)
            self.runner.assert_called_once_with(
                [
                    "qemu-img",
                    "snapshot",
                    "-c",
                    "prerequisites",
                    str(directory.resolve() / "disk.qcow2"),
                ],
                check=True,
            )


if __name__ == "__main__":
    unittest.main()
