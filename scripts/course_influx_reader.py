"""Run inside the shared InfluxDB reader Job."""

import base64
import csv
import io
import json
import os
from pathlib import Path
import re
import ssl
import sys
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import (
    HTTPRedirectHandler,
    HTTPSHandler,
    Request,
    build_opener,
)


IDENTITY = Path("/var/run/secrets/kubernetes.io/serviceaccount")
ID_PATTERN = r"[0-9a-f]{16}"


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def request(
    url,
    authorization,
    *,
    method="GET",
    body=None,
    context=None,
    accept="application/json",
):
    req = Request(
        url,
        method=method,
        headers={
            "Authorization": authorization,
            "Accept": accept,
            "Content-Type": "application/merge-patch+json"
            if method == "PATCH"
            else "application/json",
        },
        data=json.dumps(body).encode() if body is not None else None,
    )
    with build_opener(NoRedirect, HTTPSHandler(context=context)).open(
        req, timeout=15
    ) as response:
        raw = response.read()
    if accept == "text/csv":
        return raw.decode()
    return json.loads(raw) if raw else None


def verify_query(base, org, bucket, token):
    result = request(
        base + "query?" + urlencode({"org": org}),
        "Token " + token,
        method="POST",
        body={
            "query": f"from(bucket: {json.dumps(bucket)}) "
            "|> range(start: -1m) |> limit(n: 1)",
            "type": "flux",
        },
        accept="text/csv",
    )
    if any(
        row[-2:] == ["error", "reference"]
        for row in csv.reader(io.StringIO(result))
    ):
        raise RuntimeError("reader query failed")


def reconcile(
    influx,
    secret,
    org,
    bucket,
    description,
    id_key,
    token_key,
    selected,
    *,
    check_reader,
):
    buckets = influx("buckets?" + urlencode({"org": org, "name": bucket}))[
        "buckets"
    ]
    if (
        len(buckets) != 1
        or buckets[0]["name"] != bucket
        or not re.fullmatch(ID_PATTERN, buckets[0]["id"])
        or not re.fullmatch(ID_PATTERN, buckets[0]["orgID"])
    ):
        raise RuntimeError("invalid bucket")
    target = buckets[0]
    permission = {
        "action": "read",
        "resource": {
            "type": "buckets",
            "id": target["id"],
            "orgID": target["orgID"],
        },
    }
    current = secret()
    existing = current.get("data", {})
    readers = [
        auth
        for auth in influx(
            "authorizations?" + urlencode({"orgID": target["orgID"]})
        )["authorizations"]
        if auth.get("description") == description
        and auth.get("orgID") == target["orgID"]
        and re.fullmatch(ID_PATTERN, auth.get("id", ""))
    ]

    def valid(auth):
        permissions = auth.get("permissions", [])
        return (
            auth.get("status") == "active"
            and bool(auth.get("token"))
            and len(permissions) == 1
            and permissions[0]["action"] == permission["action"]
            and all(
                permissions[0]["resource"].get(key) == value
                for key, value in permission["resource"].items()
            )
        )

    def data(auth):
        return {
            key: base64.b64encode(auth[field].encode()).decode()
            for key, field in ((id_key, "id"), (token_key, "token"))
        }

    def matches(auth):
        return all(
            existing.get(key) == value for key, value in data(auth).items()
        )

    candidates = [auth for auth in readers if valid(auth)]
    if selected:
        reader = next(
            (
                auth
                for auth in candidates
                if auth["id"] == selected and matches(auth)
            ),
            None,
        )
        if reader is None:
            raise RuntimeError("reader changed before cleanup")
        stale = [auth for auth in readers if auth["id"] != selected]
        if stale:
            check_reader(reader["token"])
            for auth in stale:
                influx("authorizations/" + auth["id"], method="DELETE")
        return False

    reader = next(
        (
            auth
            for auth in candidates
            if data(auth)[token_key] == existing.get(token_key)
        ),
        candidates[0] if candidates else None,
    )
    if reader is None:
        reader = influx(
            "authorizations",
            method="POST",
            body={
                "orgID": target["orgID"],
                "description": description,
                "permissions": [permission],
            },
        )
        if not re.fullmatch(ID_PATTERN, reader.get("id", "")) or not valid(
            reader
        ):
            raise RuntimeError("invalid reader authorization")
    if not matches(reader):
        secret(
            method="PATCH",
            body={
                "metadata": {
                    "resourceVersion": current["metadata"]["resourceVersion"]
                },
                "data": data(reader),
            },
        )
    return any(auth["id"] != reader["id"] for auth in readers)


def main():
    org, bucket, description, name, id_key, token_key, selected = sys.argv[1:]
    token = "Token " + os.environ["INFLUX_ADMIN_TOKEN"]
    base = "http://influxdb:8086/api/v2/"
    namespace = (IDENTITY / "namespace").read_text().strip()
    bearer = "Bearer " + (IDENTITY / "token").read_text().strip()
    context = ssl.create_default_context(cafile=str(IDENTITY / "ca.crt"))

    def influx(path, **kwargs):
        return request(base + path, token, **kwargs)

    def secret(**kwargs):
        return request(
            f"https://kubernetes.default.svc/api/v1/namespaces/{namespace}/secrets/{name}",
            bearer,
            context=context,
            **kwargs,
        )

    stale = reconcile(
        influx,
        secret,
        org,
        bucket,
        description,
        id_key,
        token_key,
        selected,
        check_reader=lambda reader_token: verify_query(
            base, org, bucket, reader_token
        ),
    )
    if not selected:
        print("cleanup-needed" if stale else "reader-current")


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        action = "cleanup" if sys.argv[-1] else "setup"
        reason = f" with HTTP {exc.code}" if isinstance(exc, HTTPError) else ""
        sys.exit(f"InfluxDB reader {action} failed{reason}.")
