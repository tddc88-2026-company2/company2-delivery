"""Read camera metadata from environment configuration."""

import ipaddress
import json
import os
from uuid import UUID


def configured_cameras():
    """Parse the configured camera metadata."""
    raw = os.getenv("DASHBOARD_CAMERAS_JSON", "").strip()
    if not raw:
        # Preserve the legacy single-camera configuration.
        host = os.getenv("CAMERA_HOST", "").strip()
        return (
            [
                {
                    "id": "camera2",
                    "name": "Camera 2",
                    "location": "",
                    "host": host,
                    "stream_path": "camera2",
                    "camera_id": database_camera_id(
                        {
                            "id": "camera2",
                            "camera_id": os.getenv("CAMERA_ID") or None,
                        }
                    ),
                }
            ]
            if host
            else []
        )
    data = json.loads(raw)
    if not isinstance(data, list):
        raise ValueError("DASHBOARD_CAMERAS_JSON must be a JSON array")
    return parse_camera_records(data)


def parse_camera_records(data):
    """Validate records and enforce unique camera identities."""
    ids = set()
    database_ids = set()
    result = []
    for camera in data:
        if not isinstance(camera, dict):
            raise ValueError("Each camera must be an object")
        camera_id = camera.get("id")
        host = camera.get("host", "")
        if not isinstance(camera_id, str) or not camera_id or camera_id in ids:
            raise ValueError("Camera IDs must be distinct nonempty strings")
        database_id = database_camera_id(camera)
        if not isinstance(host, str) or (not host and not database_id):
            raise ValueError(
                f"Camera {camera_id} requires a host or camera_id"
            )
        if host:
            validate_camera_host(host, camera_id)
        name = camera.get("name", camera_id)
        location = camera.get("location", "")
        stream_path = camera.get("stream_path", camera_id)
        if not all(isinstance(v, str) for v in (name, location, stream_path)):
            raise ValueError("Camera metadata must contain strings")
        if database_id is not None:
            if database_id in database_ids:
                raise ValueError(f"Camera {camera_id} camera_id is not unique")
            database_ids.add(database_id)
        ids.add(camera_id)
        result.append(
            {
                "id": camera_id,
                "name": name,
                "location": location,
                "host": host,
                "stream_path": stream_path,
                "camera_id": database_id,
            }
        )
    return result


def database_camera_id(camera):
    """The optional camera_id: the camera's UUID in the cameras table.

    It is the CAMERA_ID that Part 2 writes on the camera's anomalies.
    With it, every dashboard view shows this entry's name and location
    for those anomalies, so they match the cameras page.
    """
    value = camera.get("camera_id")
    if value is None:
        return None
    try:
        return str(UUID(value))
    except (TypeError, ValueError, AttributeError):
        raise ValueError(
            f"Camera {camera['id']} camera_id must be a UUID"
        ) from None


def camera_labels(cameras):
    """Configured name and location per camera UUID, for anomaly views.

    Only cameras with a camera_id are included; anomalies from other
    cameras keep the name and location of the cameras table.
    """
    return {
        c["camera_id"]: {"name": c["name"], "location": c["location"]}
        for c in cameras
        if c.get("camera_id")
    }


def validate_camera_host(host, camera_id):
    """Require a private LAN IP without URL syntax."""
    # Reject URL syntax in camera host values.
    if any(c in host for c in "/:@?#\\"):
        raise ValueError(
            f"Camera {camera_id} host must be a hostname or IP only"
        )
    # In this deployment camera targets are on the private LAN.
    try:
        ip = ipaddress.ip_address(host)
    except ValueError:
        raise ValueError(
            "DASHBOARD_CAMERAS_JSON hosts must be private IPv4/IPv6 addresses"
        ) from None
    if (
        not ip.is_private
        or ip.is_loopback
        or ip.is_link_local
        or ip.is_multicast
    ):
        raise ValueError("Camera hosts must be private LAN addresses")
