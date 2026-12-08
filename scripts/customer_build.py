#!/usr/bin/env python3
"""Build application images from an extracted release."""

import argparse
from contextlib import nullcontext
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile

import customer_install as install
import customer_resources as resources


def inspect(reference, field):
    return json.loads(
        subprocess.check_output(
            [
                "docker",
                "buildx",
                "imagetools",
                "inspect",
                "--format",
                "{{json ." + field + "}}",
                reference,
            ],
            text=True,
        )
    )


def pinned_database(reference, architecture):
    manifest = inspect(reference, "Manifest")
    repository = reference.split("@", 1)[0]
    if ":" in repository.rsplit("/", 1)[-1]:
        repository = repository.rsplit(":", 1)[0]
    if "manifests" in manifest:
        for entry in manifest["manifests"]:
            platform = entry.get("platform", {})
            if (
                platform.get("os") == "linux"
                and platform.get("architecture") == architecture
            ):
                return f"{repository}@{entry['digest']}"
    else:
        pinned = f"{repository}@{manifest['digest']}"
        image = inspect(pinned, "Image")
        if (
            image.get("os") == "linux"
            and image.get("architecture") == architecture
        ):
            return pinned
    raise RuntimeError(f"{reference} has no linux/{architecture} image.")


def build(args):
    release = install.read_json(install.ROOT / "release-inventory.json")
    config = install.read_json(
        install.SCRIPT_DIR / "customer-config.example.json"
    )
    install.verify_release(config)
    output = args.output or Path(
        "customer-images.json" if args.registry else "customer-images.tar"
    )
    if os.path.lexists(output):
        raise RuntimeError("The output already exists. Choose a new path.")
    if not output.parent.is_dir():
        raise RuntimeError("The output directory must exist.")
    if args.registry is not None and not re.fullmatch(
        r"[a-z0-9][a-z0-9.:-]*(?:/[a-z0-9][a-z0-9._-]*)+", args.registry
    ):
        raise RuntimeError(
            "Use a registry prefix such as registry.example.org/team."
        )
    architecture = args.platform.split("/")[1]
    builder = ["--builder", args.builder] if args.builder else []
    tag = f"{release['version']}-{architecture}"
    recipes = [
        line.split()
        for line in (install.SCRIPT_DIR / "customer-build-recipes.txt")
        .read_text()
        .splitlines()
    ]
    images = {}
    for name in resources.DATABASES:
        reference = getattr(args, f"{name}_image") or config["images"][name]
        images[name] = {"reference": pinned_database(reference, architecture)}
    with tempfile.TemporaryDirectory(dir=output.parent) as folder:
        work = Path(folder).resolve()
        bundle_path = work / "bundle.tar"
        with (
            nullcontext() if args.registry else tarfile.open(bundle_path, "w")
        ) as bundle:
            for name, context, dockerfile in recipes:
                repository = (
                    f"{args.registry or resources.LOCAL_IMAGES}/{name}"
                )
                metadata = work / "metadata.json"
                archive = work / f"{name}.tar"
                export = ["--push"]
                if bundle is not None:
                    export = [
                        "--provenance=false",
                        "--output",
                        "type=oci,dest=" + str(archive),
                    ]
                subprocess.run(
                    [
                        "docker",
                        "buildx",
                        "build",
                        *builder,
                        *export,
                        "--platform",
                        args.platform,
                        "--build-arg",
                        "PROTO_SOURCE=bundled",
                        "--tag",
                        f"{repository}:{tag}",
                        "--metadata-file",
                        str(metadata),
                        "--file",
                        dockerfile,
                        context,
                    ],
                    cwd=install.ROOT,
                    check=True,
                )
                digest = install.read_json(metadata)["containerimage.digest"]
                metadata.unlink()
                if not re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
                    raise RuntimeError(
                        f"Buildx returned no valid image digest for {name}."
                    )
                images[name] = {"reference": f"{repository}@{digest}"}
                if bundle is not None:
                    bundle.add(archive, arcname=archive.name)
                    archive.unlink()
            inventory = (
                json.dumps(
                    {
                        "version": release["version"],
                        "source_commit": release["source_commit"],
                        "platform": args.platform,
                        "images": images,
                    },
                    indent=2,
                )
                + "\n"
            )
            if bundle is not None:
                data = inventory.encode()
                entry = tarfile.TarInfo("customer-images.json")
                entry.size = len(data)
                bundle.addfile(entry, io.BytesIO(data))
        if args.registry:
            with output.open("x") as stream:
                stream.write(inventory)
        else:
            os.link(bundle_path, output)
    return output


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--registry", help="Push to this registry prefix instead of exporting"
    )
    parser.add_argument(
        "--platform",
        choices=[f"linux/{arch}" for arch in resources.ARCHITECTURES],
        default="linux/amd64",
    )
    parser.add_argument(
        "--builder", help="Buildx builder (default selected builder)"
    )
    for name in resources.DATABASES:
        parser.add_argument(
            f"--{name}-image", help="Override the released database image"
        )
    parser.add_argument(
        "--output",
        type=Path,
        help=(
            "Output path (default customer-images.tar, "
            "or customer-images.json with --registry)"
        ),
    )
    args = parser.parse_args()
    try:
        output = build(args)
    except (
        OSError,
        tarfile.TarError,
        ValueError,
        RuntimeError,
        KeyError,
        subprocess.SubprocessError,
    ) as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 1
    if args.registry:
        hint = f"install --image-inventory {output} --context CONTEXT"
    else:
        hint = f"setup --images build --image-bundle {output}"
    print(f"Created {output}. Use {hint}.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
