"""Camera input, created certificates and HTTPS checks in setup."""

from contextlib import redirect_stdout
import io
import json
from pathlib import Path
import socket
import ssl
import sys
import tempfile
import threading
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import customer_cameras as cameras


def camera(name="Entrance", host="127.0.0.1", **fields):
    return {
        "name": name,
        "host": host,
        "username": "operator",
        "password": "fixture-camera-password",
        **fields,
    }


class TlsServer:
    """A local HTTPS endpoint presenting one certificate."""

    def __init__(self, cert, key):
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(cert, key)
        self.listener = socket.create_server(("127.0.0.1", 0))
        self.port = self.listener.getsockname()[1]
        self.context = context
        threading.Thread(target=self.serve, daemon=True).start()

    def serve(self):
        while True:
            try:
                connection, _ = self.listener.accept()
            except OSError:
                return
            try:
                with self.context.wrap_socket(connection, server_side=True):
                    pass
            except (OSError, ssl.SSLError):
                pass

    def close(self):
        self.listener.close()


class CameraTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.config = self.root / "customer-config.json"
        _, self.certs = cameras.files(self.config)

    def test_created_certificate_verifies_and_is_reused(self):
        cert = cameras.issue(self.certs, camera())
        key = cert.with_name("camera.key")
        ca = self.certs / "ca.crt"
        self.assertEqual((self.certs / "ca.key").stat().st_mode & 0o077, 0)
        self.assertEqual(key.stat().st_mode & 0o077, 0)
        self.assertNotIn("PRIVATE KEY", ca.read_text())
        server = TlsServer(cert, key)
        self.addCleanup(server.close)
        self.assertEqual(
            cameras.status("127.0.0.1", ca, port=server.port), "verified"
        )
        self.assertEqual(
            cameras.status("127.0.0.1", None, port=server.port),
            "certificate not trusted",
        )
        before = cert.read_bytes()
        self.assertEqual(cameras.issue(self.certs, camera()), cert)
        self.assertEqual(cert.read_bytes(), before)

    def test_a_new_host_gets_a_new_certificate_from_the_same_ca(self):
        cameras.issue(self.certs, camera(host="192.168.0.90"))
        ca = (self.certs / "ca.crt").read_bytes()
        cert = cameras.issue(self.certs, camera())
        self.assertEqual((self.certs / "ca.crt").read_bytes(), ca)
        info = cameras.certificate_info(cert)
        self.assertTrue(cameras.covers(info, "127.0.0.1"))
        self.assertFalse(cameras.covers(info, "192.168.0.90"))

    def test_status_tells_address_mismatch_from_unreachable(self):
        cert = cameras.issue(self.certs, camera(host="192.168.0.90"))
        server = TlsServer(cert, cert.with_name("camera.key"))
        self.addCleanup(server.close)
        ca = self.certs / "ca.crt"
        self.assertEqual(
            cameras.status("127.0.0.1", ca, port=server.port),
            "address mismatch",
        )
        server.close()
        self.assertEqual(
            cameras.status("127.0.0.1", ca, port=server.port), "unreachable"
        )

    def test_resolve_keeps_each_camera_id_by_name(self):
        first = cameras.resolve([camera(), camera("Lobby", "lobby.local")], [])
        self.assertEqual(first[0]["topic"], "com.axis.scene.frame.v1")
        self.assertEqual(first[0]["channel_id"], 1)
        self.assertIs(first[0]["verify_tls"], True)
        self.assertEqual(first[0]["certificate"], "public")
        again = cameras.resolve([camera("Lobby", "lobby.local")], first)
        self.assertEqual(again[0]["camera_id"], first[1]["camera_id"])
        self.assertNotEqual(first[0]["camera_id"], first[1]["camera_id"])
        self.assertNotIn("certificate", cameras.settings(first[0]))
        with self.assertRaisesRegex(RuntimeError, "differ in letters"):
            cameras.resolve([camera("Gate A"), camera("gate-a")], [])

    def test_camera_input_file_must_be_private(self):
        path = self.root / "cameras.json"
        path.write_text(json.dumps([camera()]))
        path.chmod(0o644)
        with self.assertRaisesRegex(RuntimeError, "chmod 600"):
            cameras.read_input(path)
        path.chmod(0o600)
        self.assertEqual(cameras.read_input(path), [camera()])

    def test_bundle_joins_created_and_supplied_cas_without_keys(self):
        cameras.issue(self.certs, camera())
        supplied = self.root / "org-ca.pem"
        supplied.write_text((self.certs / "ca.crt").read_text())
        path = self.root / "bundle.pem"
        live = [
            {"certificate": "create"},
            {"certificate": str(supplied)},
            {"certificate": "public"},
        ]
        self.assertEqual(cameras.bundle(live, self.certs, path), path)
        self.assertEqual(path.read_text().count("BEGIN CERTIFICATE"), 2)
        self.assertIsNone(
            cameras.bundle([{"certificate": "public"}], self.certs, path)
        )
        self.assertFalse(path.exists())
        supplied.write_text(
            supplied.read_text() + (self.certs / "ca.key").read_text()
        )
        with self.assertRaisesRegex(RuntimeError, "public CA certificates"):
            cameras.bundle(live, self.certs, path)

    def test_prepare_guides_the_upload_and_reports_it_not_installed(self):
        live = cameras.resolve([camera(certificate="create")], [])
        output = io.StringIO()
        with (
            patch.object(
                cameras, "status", return_value="certificate not trusted"
            ),
            redirect_stdout(output),
        ):
            cafile, statuses = cameras.prepare(
                live, self.config, interactive=False
            )
        self.assertEqual(
            statuses, {"Entrance": "certificate not installed yet"}
        )
        self.assertIn("Security → Certificates", output.getvalue())
        self.assertIn("Accounts → Authentication", output.getvalue())
        self.assertIn(f"https://{live[0]['host']}/", output.getvalue())
        self.assertIn(str(self.certs / "entrance"), output.getvalue())
        self.assertNotIn("fixture-camera-password", output.getvalue())
        guest = json.loads(cameras.guest_input(live, cafile))
        self.assertEqual(
            guest[0]["certificate"], "../analytics-inputs/camera-ca.pem"
        )
        self.assertEqual(guest[0]["camera_id"], live[0]["camera_id"])

    def test_interactive_upload_rechecks_until_verified(self):
        live = cameras.resolve([camera(certificate="create")], [])
        with (
            patch.object(
                cameras,
                "status",
                side_effect=["certificate not trusted", "verified"],
            ),
            patch("builtins.input", return_value="") as answer,
            redirect_stdout(io.StringIO()),
        ):
            _, statuses = cameras.prepare(live, self.config, interactive=True)
        self.assertEqual(statuses, {"Entrance": "verified"})
        answer.assert_called_once()

    def test_prompt_asks_for_each_camera_and_hides_the_password(self):
        answers = [
            "y",
            "Entrance",
            "192.168.0.90",
            "operator",
            "",
            "",
            "",
            "y",
            "Lobby",
            "192.168.0.91",
            "operator",
            "2",
            "rtsp://192.168.0.91/stream",
            "3",
            "",
        ]
        with (
            patch("builtins.input", side_effect=answers),
            patch.object(
                cameras.getpass, "getpass", return_value="secret"
            ) as hidden,
            redirect_stdout(io.StringIO()),
        ):
            result = cameras.prompt()
        self.assertEqual(hidden.call_count, 2)
        self.assertEqual(
            [(c["name"], c["channel_id"], c["certificate"]) for c in result],
            [("Entrance", 1, "create"), ("Lobby", 2, "public")],
        )
        self.assertEqual(result[1]["rtsp_url"], "rtsp://192.168.0.91/stream")
        with patch("builtins.input", return_value=""):
            self.assertEqual(cameras.prompt(), [])


if __name__ == "__main__":
    unittest.main()
