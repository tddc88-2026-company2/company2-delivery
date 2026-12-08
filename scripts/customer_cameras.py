"""Live cameras in setup: input, certificates and HTTPS checks."""

import getpass
import ipaddress
import json
import os
from pathlib import Path
import re
import socket
import ssl
import subprocess
import tempfile
import time
from uuid import uuid4
import warnings

import customer_install as install

TOPIC = "com.axis.scene.frame.v1"
CA_DAYS = 1825
CAMERA_DAYS = 730
# Reissue a camera certificate this long before it expires.
RENEW_SECONDS = 30 * 86400
# OpenSSL's X509_V_ERR_HOSTNAME_MISMATCH and _IP_ADDRESS_MISMATCH.
ADDRESS_MISMATCH = (62, 64)
VERIFIED = "verified"


def files(config):
    """The saved camera input and the folder of created certificates."""
    return (
        config.with_name(config.name + ".cameras.json"),
        config.with_name("camera-certs"),
    )


def read_input(path):
    """Cameras from a --cameras file, which holds camera passwords."""
    if os.name != "nt" and path.stat().st_mode & 0o077:
        install.fail(f"Restrict {path} to your user: chmod 600 {path}")
    cameras = install.read_json(path)
    if not isinstance(cameras, list):
        install.fail(f"{path} must contain a JSON array of cameras.")
    return cameras


def ask(label, default=""):
    hint = f" [{default}]" if default else ""
    return input(f"{label}{hint}: ").strip() or default


def yes(label):
    return ask(f"{label} [y/N]").lower() in ("y", "yes")


def password(name):
    with warnings.catch_warnings():
        warnings.simplefilter("error", getpass.GetPassWarning)
        try:
            value = getpass.getpass(f"Password for {name}: ")
        except getpass.GetPassWarning:
            install.fail("Use a terminal or supply --cameras.")
    return value or install.fail("Supply the camera password.")


def prompt():
    cameras = []
    if not yes("Configure a live camera now?"):
        return cameras
    while True:
        name = ask("Camera name", f"Camera {len(cameras) + 1}")
        camera = {
            "name": name,
            "host": ask("Camera host or IP address"),
            "username": ask("Camera username"),
            "password": password(name),
            "channel_id": ask("Channel", "1"),
        }
        if not camera["channel_id"].isdigit():
            install.fail("The channel must be a positive whole number.")
        camera["channel_id"] = int(camera["channel_id"])
        if rtsp := ask("RTSP URL override (Enter for the default)"):
            camera["rtsp_url"] = rtsp
        print(
            "How should setup trust this camera's HTTPS certificate?\n"
            "  1) Create a certificate for it (recommended for new cameras)\n"
            "  2) I have our organization's CA file\n"
            "  3) It already has a publicly trusted certificate"
        )
        choice = ask("Choice", "1")
        if choice == "2":
            camera["certificate"] = str(
                Path(ask("CA PEM file")).expanduser().resolve()
            )
        else:
            camera["certificate"] = "public" if choice == "3" else "create"
        cameras.append(camera)
        if not yes("Add another camera?"):
            return cameras


def resolve(cameras, saved):
    """Fill defaults; keep each camera's UUID by name on retries."""
    ids = {
        camera.get("name"): camera.get("camera_id")
        for camera in saved
        if isinstance(camera, dict)
    }
    result = []
    for index, camera in enumerate(cameras, start=1):
        if not isinstance(camera, dict):
            install.fail("Each camera must be a JSON object.")
        camera = {
            "name": f"Camera {index}",
            "verify_tls": True,
            "channel_id": 1,
            "topic": TOPIC,
            "certificate": "public",
            **camera,
        }
        camera.setdefault("camera_id", ids.get(camera["name"]) or str(uuid4()))
        certificate = camera["certificate"]
        if not isinstance(certificate, str) or not certificate:
            install.fail(
                f"{camera['name']}: certificate must be create, public or a"
                " CA PEM path."
            )
        result.append(camera)
    install.validate_cameras(
        [settings(camera) for camera in result], fallback_id=None
    )
    if len({folder(camera["name"]) for camera in result}) != len(result):
        install.fail("Use camera names that differ in letters or digits.")
    return result


def settings(camera):
    """The camera as stored in the installation config."""
    return {k: v for k, v in camera.items() if k != "certificate"}


def folder(name):
    return re.sub(r"[^A-Za-z0-9._-]+", "-", name).strip("-.").lower()


def openssl(*args, cwd):
    subprocess.run(
        ["openssl", *args],
        cwd=cwd,
        check=True,
        capture_output=True,
    )


def certificate_info(path):
    return ssl._ssl._test_decode_cert(str(path))


def covers(info, host):
    try:
        ip = ipaddress.ip_address(host)
    except ValueError:
        return ("DNS", host.lower()) in {
            (kind, value.lower())
            for kind, value in info.get("subjectAltName", ())
        }
    return any(
        kind == "IP Address" and ipaddress.ip_address(value) == ip
        for kind, value in info.get("subjectAltName", ())
    )


def authority(directory):
    """Create the installation's camera CA once; its key stays here."""
    directory.mkdir(mode=0o700, exist_ok=True)
    directory.chmod(0o700)
    ca, key = directory / "ca.crt", directory / "ca.key"
    if ca.is_file() and key.is_file():
        return ca, key
    with tempfile.TemporaryDirectory(dir=directory) as work:
        work = Path(work)
        (work / "ca.conf").write_text(
            "[req]\ndistinguished_name = name\nprompt = no\n"
            "[name]\nCN = Camera Analytics camera CA "
            + uuid4().hex[:8]
            + "\n[ca]\nbasicConstraints = critical,CA:TRUE,pathlen:0\n"
            "keyUsage = critical,keyCertSign,cRLSign\n"
            "subjectKeyIdentifier = hash\n"
            "authorityKeyIdentifier = keyid:always\n"
        )
        openssl("genrsa", "-out", "ca.key", "3072", cwd=work)
        (work / "ca.key").chmod(0o600)
        openssl(
            "req",
            "-x509",
            "-new",
            "-sha256",
            "-key",
            "ca.key",
            "-config",
            "ca.conf",
            "-extensions",
            "ca",
            "-days",
            str(CA_DAYS),
            "-out",
            "ca.crt",
            cwd=work,
        )
        (work / "ca.key").replace(key)
        (work / "ca.crt").replace(ca)
    return ca, key


def issue(directory, camera):
    """Sign a certificate for the camera's host, or keep a valid one."""
    ca, ca_key = authority(directory)
    target = directory / folder(camera["name"])
    cert, key = target / "camera.crt", target / "camera.key"
    host = camera["host"]
    if cert.is_file() and key.is_file():
        info = certificate_info(cert)
        if (
            covers(info, host)
            and ssl.cert_time_to_seconds(info["notAfter"])
            > time.time() + RENEW_SECONDS
            and info["issuer"] == certificate_info(ca)["subject"]
        ):
            return cert
    target.mkdir(mode=0o700, exist_ok=True)
    try:
        ipaddress.ip_address(host)
        name = f"IP:{host}"
    except ValueError:
        name = f"DNS:{host}"
    with tempfile.TemporaryDirectory(dir=target) as work:
        work = Path(work)
        (work / "camera.conf").write_text(
            "[req]\ndistinguished_name = name\nprompt = no\n"
            f"[name]\nCN = {host}\n"
            f"[camera]\nsubjectAltName = {name}\n"
            "basicConstraints = critical,CA:FALSE\n"
            "keyUsage = critical,digitalSignature,keyEncipherment\n"
            "extendedKeyUsage = serverAuth\n"
            # Python 3.13+ verifies strictly: both key identifiers.
            "subjectKeyIdentifier = hash\n"
            "authorityKeyIdentifier = keyid\n"
        )
        openssl("genrsa", "-out", "camera.key", "2048", cwd=work)
        (work / "camera.key").chmod(0o600)
        openssl(
            "req",
            "-new",
            "-key",
            "camera.key",
            "-config",
            "camera.conf",
            "-out",
            "camera.csr",
            cwd=work,
        )
        openssl(
            "x509",
            "-req",
            "-sha256",
            "-in",
            "camera.csr",
            "-CA",
            str(ca.resolve()),
            "-CAkey",
            str(ca_key.resolve()),
            "-CAcreateserial",
            "-CAserial",
            "ca.srl",
            "-extfile",
            "camera.conf",
            "-extensions",
            "camera",
            "-days",
            str(CAMERA_DAYS),
            "-out",
            "camera.crt",
            cwd=work,
        )
        (work / "camera.key").replace(key)
        (work / "camera.crt").replace(cert)
    return cert


def read_ca(path):
    try:
        pem = Path(path).read_text()
        if re.search(r"-----BEGIN [^-]*PRIVATE KEY-----", pem):
            install.fail(f"{path} must contain public CA certificates only.")
        ssl.create_default_context().load_verify_locations(cadata=pem)
    except (OSError, ValueError, ssl.SSLError) as exc:
        install.fail(f"Cannot load camera CA file {path}: {exc}")
    return pem.strip() + "\n"


def bundle(cameras, directory, path):
    """One PEM bundle of every CA the cameras need, or None."""
    sources = []
    for camera in cameras:
        source = camera["certificate"]
        if source == "create":
            source = str(directory / "ca.crt")
        if source != "public" and source not in sources:
            sources.append(source)
    if not sources:
        path.unlink(missing_ok=True)
        return None
    path.write_text("".join(read_ca(source) for source in sources))
    return path


def status(host, cafile, *, port=443, timeout=5):
    """The camera's HTTPS certificate as ingestion will see it."""
    context = ssl.create_default_context(cafile=cafile)
    try:
        with (
            socket.create_connection((host, port), timeout=timeout) as raw,
            context.wrap_socket(raw, server_hostname=host),
        ):
            return VERIFIED
    except ssl.SSLCertVerificationError as exc:
        if exc.verify_code in ADDRESS_MISMATCH:
            return "address mismatch"
        return "certificate not trusted"
    except (OSError, ssl.SSLError):
        return "unreachable"


def prepare(cameras, config, *, interactive):
    """Create certificates, guide their upload and check every camera.

    Returns the CA bundle path (or None) and each camera's HTTPS status.
    """
    _, directory = files(config)
    for camera in cameras:
        if camera["certificate"] == "create":
            issue(directory, camera)
    cafile = bundle(
        cameras, directory, config.with_name(config.name + ".camera-ca.pem")
    )
    statuses = {}
    for camera in cameras:
        name, host = camera["name"], camera["host"]
        result = status(host, cafile)
        while camera["certificate"] == "create" and result != VERIFIED:
            target = directory / folder(name)
            url = f"https://[{host}]/" if ":" in host else f"https://{host}/"
            print(
                f"{name} ({host}): in the camera's web page, {url}, open"
                " the menu and go to System → Security → Certificates."
                " Choose Add certificate, then upload a client-server"
                " certificate with a separate private key:"
                f" {target / 'camera.crt'} and"
                f" {target / 'camera.key'}, and give it a name. Then go to"
                " System → Accounts → Authentication, under HTTP and HTTPS"
                " click Certificates, switch to the certificate with that"
                " name, and save."
            )
            if not interactive or ask(
                "Press Enter when done (or s to skip and finish later)"
            ).lower() in ("s", "skip"):
                break
            result = status(host, cafile)
        if result == "certificate not trusted" and (
            camera["certificate"] == "create"
        ):
            result = "certificate not installed yet"
        statuses[name] = result
        print(f"{name} ({host}): HTTPS {result}")
    return cafile, statuses


def summary(cameras, statuses):
    if not cameras:
        print("Cameras: none. The dashboard runs without live ingestion.")
        return
    print(
        "Cameras: ingestion is deployed. Deployment does not prove that a"
        " camera delivers metadata or video."
    )
    for camera in cameras:
        result = statuses.get(camera["name"], "not checked")
        print(f"  {camera['name']} ({camera['host']}): HTTPS {result}")


def guest_input(cameras, cafile):
    """The cameras for setup inside the managed VM, with created
    certificates replaced by the transferred CA bundle."""
    return json.dumps(
        [
            {
                **settings(camera),
                "certificate": (
                    "../analytics-inputs/camera-ca.pem" if cafile else "public"
                ),
            }
            for camera in cameras
        ]
    )
