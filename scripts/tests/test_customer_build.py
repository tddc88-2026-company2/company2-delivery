"""Check the build and deploy inventory handoff without Docker."""

import argparse
from copy import deepcopy
import json
from pathlib import Path
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import Mock, patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import customer_build as build  # noqa: E402
import customer_install as install  # noqa: E402
import customer_resources as resources  # noqa: E402
import customer_setup as setup  # noqa: E402


class CustomerBuildTests(unittest.TestCase):
    def test_build_exports_inventory_and_selects_arm64_for_pods(self):
        ref = "sha256:" + "a" * 64
        app_ref = "sha256:" + "b" * 64
        config = install.read_json(
            install.SCRIPT_DIR / "customer-config.example.json"
        )
        config["release"] = {"tag": "v1.2.3", "commit": "f" * 40}
        for name in install.IMAGES:
            config["images"][name] = f"original/{name}@{ref}"
        release = {
            "version": "v1.2.3",
            "source_commit": "f" * 40,
            "images": {
                name: {"reference": image}
                for name, image in config["images"].items()
            },
        }
        manifest = {
            "manifests": [
                {
                    "platform": {"os": "linux", "architecture": arch},
                    "digest": digest,
                }
                for arch, digest in (("amd64", app_ref), ("arm64", ref))
            ],
        }
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            inventory = root / "release-inventory.json"
            inventory.write_text(json.dumps(release))
            scripts = root / "scripts"
            scripts.mkdir()
            (scripts / "customer-config.example.json").write_text(
                json.dumps(config)
            )
            recipes = (
                install.SCRIPT_DIR / "customer-build-recipes.txt"
            ).read_text()
            (scripts / "customer-build-recipes.txt").write_text(recipes)
            args = argparse.Namespace(
                output=root / "customer-images.json",
                builder=None,
                postgres_image=None,
                influxdb_image=None,
                platform="linux/arm64",
                registry="registry.test:5000/customer",
            )

            def emit_metadata(command, **kwargs):
                self.assertEqual(kwargs["cwd"], root)
                self.assertEqual(
                    command[command.index("--platform") + 1], "linux/arm64"
                )
                self.assertIn("PROTO_SOURCE=bundled", command)
                metadata = Path(command[command.index("--metadata-file") + 1])
                metadata.write_text(
                    json.dumps({"containerimage.digest": app_ref})
                )

            with (
                patch.object(install, "ROOT", root),
                patch.object(install, "SCRIPT_DIR", scripts),
                patch.object(build, "inspect", return_value={"manifests": []}),
                patch.object(build.subprocess, "run") as docker,
            ):
                with self.assertRaisesRegex(RuntimeError, "no linux/arm64"):
                    build.build(args)
                docker.assert_not_called()
                self.assertFalse(args.output.exists())

            with (
                patch.object(install, "ROOT", root),
                patch.object(install, "SCRIPT_DIR", scripts),
                patch.object(build, "inspect", return_value=manifest),
                patch.object(
                    build.subprocess, "run", side_effect=emit_metadata
                ) as docker,
            ):
                build.build(args)
                expected = {
                    "part1": ("part1/Dockerfile", "."),
                    "part2": ("part2/Dockerfile", "part2"),
                    "part3": ("part3/backend/Dockerfile", "part3/backend"),
                    "frontend": (
                        "part3/frontend/Dockerfile",
                        "part3/frontend",
                    ),
                    "ingestion": ("ingestion/Dockerfile", "."),
                    "video-service": ("video-service/Dockerfile", "."),
                }
                self.assertEqual(
                    {
                        tuple(call.args[0][-2:])
                        for call in docker.call_args_list
                    },
                    set(expected.values()),
                )
                self.assertEqual(docker.call_count, len(expected))
                install.apply_customer_inventory(
                    config, install.read_json(args.output)
                )
                self.assertEqual(config["architecture"], "arm64")
                for name in expected:
                    self.assertEqual(
                        config["images"][name],
                        f"registry.test:5000/customer/{name}@{app_ref}",
                    )
                self.assertEqual(
                    config["images"]["postgres"], f"original/postgres@{ref}"
                )
                for item in (
                    resources.workload(config, "part1", 50051, []),
                    resources.setup_job(config),
                    resources.replay_job(config, "test"),
                ):
                    pod = item["spec"]["template"]["spec"]
                    self.assertEqual(
                        pod["nodeSelector"]["kubernetes.io/arch"], "arm64"
                    )

    def test_local_bundle_round_trip(self):
        digest = "sha256:" + "a" * 64
        config = install.new_config(None)
        config["release"] = {"tag": "v1.2.3", "commit": "f" * 40}
        publish_config = {
            "release": config["release"],
            "images": {
                name: f"released.test/team/{name}@{digest}"
                for name in install.IMAGES
            },
        }
        release = {
            "version": "v1.2.3",
            "source_commit": "f" * 40,
            "images": {
                name: {"reference": image}
                for name, image in publish_config["images"].items()
            },
        }
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            scripts = root / "scripts"
            scripts.mkdir()
            (root / "release-inventory.json").write_text(json.dumps(release))
            (scripts / "customer-config.example.json").write_text(
                json.dumps(publish_config)
            )
            (scripts / "customer-build-recipes.txt").write_bytes(
                (
                    install.SCRIPT_DIR / "customer-build-recipes.txt"
                ).read_bytes()
            )
            args = argparse.Namespace(
                output=root / "customer-images.tar",
                builder=None,
                registry=None,
                platform="linux/amd64",
                postgres_image=None,
                influxdb_image=None,
            )

            def export_image(command, **kwargs):
                self.assertNotIn("--push", command)
                self.assertIn("--provenance=false", command)
                output = command[command.index("--output") + 1]
                self.assertTrue(output.startswith("type=oci,dest="))
                Path(output.split("dest=", 1)[1]).write_bytes(b"mock OCI tar")
                Path(command[command.index("--metadata-file") + 1]).write_text(
                    json.dumps({"containerimage.digest": digest})
                )

            with (
                patch.object(install, "ROOT", root),
                patch.object(install, "SCRIPT_DIR", scripts),
                patch.object(
                    build,
                    "pinned_database",
                    side_effect=lambda image, _: image,
                ),
                patch.object(
                    build.subprocess, "run", side_effect=export_image
                ),
            ):
                self.assertEqual(build.build(args), args.output)
                with self.assertRaisesRegex(RuntimeError, "already exists"):
                    build.build(args)
            with tarfile.open(args.output) as bundle:
                self.assertEqual(len(bundle.getmembers()), 7)

            cluster = Mock(config=config, timeout=600, request_timeout=120)
            cluster.run.return_value.stdout = json.dumps(
                {
                    "items": [
                        {
                            "metadata": {
                                "labels": {"kubernetes.io/arch": "amd64"}
                            }
                        }
                    ]
                }
            )

            def load(path, settings=config):
                with tarfile.open(path) as bundle:
                    setup.bundle_config(settings, bundle)
                    install.import_bundle(cluster, bundle)

            with patch.object(install.subprocess, "run") as k3s:
                imported_images = set()

                def runtime(command, **kwargs):
                    if "import" in command:
                        repository = command[command.index("--base-name") + 1]
                        imported_images.add(f"{repository}@{digest}")
                        return Mock(returncode=0)
                    present = command[-1] in imported_images
                    status = {"repoDigests": [command[-1]]}
                    return Mock(
                        returncode=0 if present else 1,
                        stdout=json.dumps({"status": status}),
                    )

                k3s.side_effect = runtime
                load(args.output)
                commands = [call.args[0] for call in k3s.call_args_list]
                self.assertEqual(len(commands), 18)
                for before, imported, after in zip(
                    commands[::3], commands[1::3], commands[2::3]
                ):
                    repository = imported[imported.index("--base-name") + 1]
                    self.assertIn("--digests", imported)
                    self.assertEqual(
                        before,
                        [
                            "k3s",
                            "crictl",
                            "inspecti",
                            f"{repository}@{digest}",
                        ],
                    )
                    self.assertEqual(before, after)
                k3s.reset_mock()
                # Resume imports only the missing image.
                imported_images.pop()
                load(args.output)
                self.assertEqual(
                    sum(
                        "import" in call.args[0] for call in k3s.call_args_list
                    ),
                    1,
                )
                k3s.reset_mock()
                different_config = deepcopy(config)
                different_config["images"]["frontend"] = (
                    f"{resources.LOCAL_IMAGES}/frontend@sha256:" + "b" * 64
                )
                with self.assertRaisesRegex(
                    RuntimeError, "bundle differs from the saved installation"
                ):
                    load(args.output, different_config)
                k3s.assert_not_called()

                malformed = root / "malformed.tar"
                for variant, frontend_names in (
                    ("missing", ()),
                    ("extra", ("frontend.tar", "extra.tar")),
                    ("renamed", ("renamed.tar",)),
                ):
                    with self.subTest(bundle=variant):
                        with (
                            tarfile.open(args.output) as source,
                            tarfile.open(malformed, "w") as target,
                        ):
                            for member in source:
                                names = (
                                    frontend_names
                                    if member.name == "frontend.tar"
                                    else (member.name,)
                                )
                                for name in names:
                                    member.name = name
                                    target.addfile(
                                        member, source.extractfile(member)
                                    )
                        with self.assertRaisesRegex(
                            RuntimeError, "Invalid image bundle"
                        ):
                            load(malformed)
                        k3s.assert_not_called()

                cluster.run.return_value.stdout = '{"items": []}'
                with self.assertRaisesRegex(RuntimeError, "one K3s node"):
                    load(args.output)
                k3s.assert_not_called()
            for manifest in (
                resources.workload(config, "part1", 50051, []),
                resources.replay_job(config, "test"),
                resources.influx_reader_job(config, "script", ""),
            ):
                pod = manifest["spec"]["template"]["spec"]
                self.assertEqual(
                    pod["containers"][0]["imagePullPolicy"], "Never"
                )
            postgres = resources.workload(config, "postgres", 5432, [])
            self.assertEqual(
                postgres["spec"]["template"]["spec"]["containers"][0][
                    "imagePullPolicy"
                ],
                "IfNotPresent",
            )
