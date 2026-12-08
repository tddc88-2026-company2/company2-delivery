"""Customer Kubernetes resources, independent of staging."""

import base64
import hashlib
import json
from uuid import UUID


LABEL = {"app.kubernetes.io/managed-by": "analytics-customer-install"}
APPS = ("part1", "part2", "part3", "frontend", "video-service")
DATABASES = ("postgres", "influxdb")
LOCAL_IMAGES = "localhost/camera-analytics"
ARCHITECTURES = ("amd64", "arm64")
INFLUX_ORG = "company2"
INFLUX_BUCKET = "analytics_data"
INFLUX_READER_JOB = "part3-influx-reader"
INFLUX_READER_SECRET = "part3-influxdb-reader"
INFLUX_READER_TOKEN = "PART3_INFLUXDB_TOKEN"
INFLUX_READER_ID = "PART3_INFLUXDB_AUTH_ID"
INFLUX_READER_DESCRIPTION = "analytics-part3-reader (T3-34)"
PART3_AI_SECRET = "part3-ai"
COURSE_RESOURCES = {
    "frontend": ("256m", "256Mi", "1", "256Mi"),
    "part2": ("256m", "256Mi", "1", "256Mi"),
    "part3": ("256m", "256Mi", "1", "512Mi"),
    "postgres": ("256m", "256Mi", "1", "512Mi"),
    "influxdb": ("500m", "512Mi", "1", "1Gi"),
    "video-service": ("100m", "128Mi", "1", "512Mi"),
}
COURSE_CLAIMS = {
    "postgres": "postgres-data-postgres-0",
    "influxdb": "influxdb-data-influxdb-0",
}
COURSE_DATA_DIRECTORY = "canonical-staging-v1"
VIDEO_RETENTION_PROFILES = {"20m": (20, 2, 1), "24h": (1440, 48, 2)}
DEVELOPER_CAMERAS = (
    "00000000-0000-0000-0000-0000000000d1",
    "00000000-0000-0000-0000-0000000000d2",
)

SNAPSHOT_PORT = 8090
CAMERA_CA_PATH = "/run/camera-ca"
CAMERA_CA_CONFIGMAP = "camera-snapshot-ca"


def camera_ids(config):
    """Each camera's UUID; an older single entry uses camera_id."""
    return [
        camera.get("camera_id", config["camera_id"])
        for camera in config["cameras"]
    ]


def camera_ca_file(config):
    # camera_snapshot_ca_file: its older, snapshot-only name.
    return config.get("camera_ca_file") or config.get(
        "camera_snapshot_ca_file", ""
    )


def camera_snapshots_enabled(config):
    return bool(config["cameras"]) and config.get("camera_snapshots", True)


def resource(kind, name, spec=None, **fields):
    version = "v1"
    if kind in ("Deployment", "StatefulSet"):
        version = "apps/v1"
    elif kind == "Job":
        version = "batch/v1"
    elif kind == "NetworkPolicy":
        version = "networking.k8s.io/v1"
    elif kind in ("Role", "RoleBinding"):
        version = "rbac.authorization.k8s.io/v1"
    result = {
        "apiVersion": version,
        "kind": kind,
        "metadata": {"name": name, "labels": LABEL.copy()},
        **fields,
    }
    if spec is not None:
        result["spec"] = spec
    return result


def secret_env(name, key=None, secret="database-credentials"):
    return {
        "name": name,
        "valueFrom": {"secretKeyRef": {"name": secret, "key": key or name}},
    }


def env(values):
    return [
        {"name": key, "value": str(value)} for key, value in values.items()
    ]


def credentials(config):
    passwords = config["credentials"]
    data = {
        "POSTGRES_USER": "analytics_user",
        "POSTGRES_DB": "analytics",
        "INFLUXDB_INIT_USERNAME": "admin",
        **passwords,
        "DATABASE_URL": "postgresql://analytics_user:"
        + passwords["POSTGRES_PASSWORD"]
        + "@postgres:5432/analytics",
        "PART3_DATABASE_URL": "postgresql://part3_user:"
        + passwords["PART3_DB_PASSWORD"]
        + "@postgres:5432/analytics",
    }
    return {
        key: base64.b64encode(value.encode()).decode()
        for key, value in data.items()
    }


def service(name, port, headless=False):
    spec = {
        "type": "ClusterIP",
        "selector": {"app": name},
        "ports": [{"name": "service", "port": port, "targetPort": port}],
    }
    if headless:
        spec["clusterIP"] = "None"
    return resource("Service", name, spec)


def database_claim(config, name):
    return (
        COURSE_CLAIMS[name]
        if config.get("course_managed")
        else f"data-{name}-0"
    )


def workload(
    config, name, port, variables, probe=None, stateful=False, readiness=None
):
    container = {
        "name": name,
        "image": config["images"][name],
        "imagePullPolicy": (
            "Never"
            if config.get("preloaded_images") and name not in DATABASES
            else "IfNotPresent"
        ),
        "env": variables,
        "ports": [{"name": "service", "containerPort": port}],
    }
    if probe is not None:
        container.update(
            startupProbe={**probe, "periodSeconds": 5, "failureThreshold": 60},
            readinessProbe={
                **(readiness or probe),
                "periodSeconds": 5,
                "timeoutSeconds": 3,
            },
        )
    spec = {
        "replicas": 1,
        "selector": {"matchLabels": {"app": name}},
        "template": {
            "metadata": {"labels": {"app": name, **LABEL}},
            "spec": {
                "automountServiceAccountToken": False,
                "nodeSelector": {
                    "kubernetes.io/os": "linux",
                    "kubernetes.io/arch": config.get("architecture", "amd64"),
                },
                "containers": [container],
            },
        },
    }
    if config.get("course_managed") and name in COURSE_RESOURCES:
        cpu, memory, max_cpu, max_memory = COURSE_RESOURCES[name]
        container["resources"] = {
            "requests": {"cpu": cpu, "memory": memory},
            "limits": {"cpu": max_cpu, "memory": max_memory},
        }
    if config.get("image_pull_secret") and (
        name not in DATABASES or "architecture" in config
    ):
        spec["template"]["spec"]["imagePullSecrets"] = [
            {"name": config["image_pull_secret"]}
        ]
    if stateful:
        spec["serviceName"] = name
        if config.get("prepared_namespace"):
            spec["template"]["spec"]["volumes"] = [
                {
                    "name": "data",
                    "persistentVolumeClaim": {
                        "claimName": database_claim(config, name)
                    },
                }
            ]
        else:
            claim = {
                "accessModes": ["ReadWriteOnce"],
                "resources": {
                    "requests": {"storage": config["storage"][name]}
                },
            }
            if config["storage_class"]:
                claim["storageClassName"] = config["storage_class"]
            spec["volumeClaimTemplates"] = [
                {
                    "metadata": {"name": "data", "labels": LABEL.copy()},
                    "spec": claim,
                }
            ]
        container["volumeMounts"] = [
            {
                "name": "data",
                "mountPath": "/var/lib/postgresql/data"
                if name == "postgres"
                else "/var/lib/influxdb2",
            }
        ]
        if config.get("course_managed"):
            container["volumeMounts"][0]["subPath"] = COURSE_DATA_DIRECTORY
            if name == "postgres":
                # Create the subdirectory as the pinned image's postgres
                # user, which already owns the legacy data directory.
                spec["template"]["spec"]["initContainers"] = [
                    {
                        "name": "prepare-data-directory",
                        "image": config["images"][name],
                        "securityContext": {
                            "runAsUser": 70,
                            "runAsNonRoot": True,
                        },
                        "command": [
                            "sh",
                            "-ec",
                            'test ! -L "$1"; mkdir -p "$1"',
                            "sh",
                            f"/retained/{COURSE_DATA_DIRECTORY}",
                        ],
                        "volumeMounts": [
                            {"name": "data", "mountPath": "/retained"}
                        ],
                    }
                ]
    else:
        # Stop the previous writer before starting its replacement.
        spec["strategy"] = {"type": "Recreate"}
    return resource("StatefulSet" if stateful else "Deployment", name, spec)


def http_probe(port, path="/health"):
    return {"httpGet": {"path": path, "port": port}}


def databases(config):
    postgres = workload(
        config,
        "postgres",
        5432,
        [
            secret_env(key)
            for key in ("POSTGRES_USER", "POSTGRES_PASSWORD", "POSTGRES_DB")
        ]
        + env({"PGDATA": "/var/lib/postgresql/data/pgdata"}),
        {
            "exec": {
                "command": [
                    "sh",
                    "-ec",
                    'pg_isready -U "$POSTGRES_USER" -d "$POSTGRES_DB"',
                ]
            }
        },
        stateful=True,
    )
    influx = workload(
        config,
        "influxdb",
        8086,
        env(
            {
                "DOCKER_INFLUXDB_INIT_MODE": "setup",
                "DOCKER_INFLUXDB_INIT_ORG": INFLUX_ORG,
                "DOCKER_INFLUXDB_INIT_BUCKET": INFLUX_BUCKET,
            }
        )
        + [
            secret_env("DOCKER_INFLUXDB_INIT_" + target, source)
            for target, source in (
                ("USERNAME", "INFLUXDB_INIT_USERNAME"),
                ("PASSWORD", "INFLUXDB_INIT_PASSWORD"),
                ("ADMIN_TOKEN", "INFLUXDB_TOKEN"),
            )
        ],
        http_probe(8086),
        stateful=True,
    )
    return [
        service("postgres", 5432, True),
        postgres,
        service("influxdb", 8086, True),
        influx,
    ]


def processing(config):
    common = env(
        {
            "INFLUXDB_URL": "http://influxdb:8086",
            "INFLUXDB_ORG": INFLUX_ORG,
            "INFLUXDB_BUCKET": INFLUX_BUCKET,
        }
    ) + [secret_env("INFLUXDB_TOKEN")]
    result = [
        service("part1", 50051),
        workload(
            config, "part1", 50051, common, {"tcpSocket": {"port": 50051}}
        ),
        service("video-service", 50053),
        video_service(config),
        service("part2", 8001),
        workload(
            config,
            "part2",
            8001,
            common
            + [secret_env("DATABASE_URL")]
            + env(
                {
                    "HTTP_PORT": "8001",
                    "TIMEZONE": config["timezone"],
                    "CAMERA_ID": config["camera_id"],
                    "BASELINE_TRAINING_MONTHS": "4",
                    "BASELINE_MAX_AGE_DAYS": "14",
                    "DEMO_BASELINE_STUBS": "false",
                }
            )
            + (
                # The default is 1 s; staging starts at 2 s until
                # its cycles are measured.
                env(
                    {
                        "PROCESSING_RECEIPTS": "true",
                        "PROCESSING_INTERVAL": "2s",
                    }
                )
                if config.get("course_managed")
                else []
            ),
            http_probe(8001),
            # Ready only while processing cycles succeed.
            readiness=http_probe(8001, "/ready"),
        ),
    ]

    if config.get("developer_feed"):
        result.append(service("developer-receiver", 8090))
        result.append(
            workload(
                {
                    **config,
                    "images": {
                        "developer-receiver": config["images"]["ingestion"]
                    },
                },
                "developer-receiver",
                8090,
                env(
                    {
                        "PART1_GRPC_HOST": "part1",
                        "PART1_GRPC_PORT": "50051",
                        "DEVELOPER_STREAM_PORT": "8090",
                        "DEVELOPER_CAMERA_STREAMING_ENABLED": "true",
                        "DEVELOPER_SNAPSHOT_CAMERAS": (
                            " ".join(DEVELOPER_CAMERAS)
                            if config.get("camera_snapshots", True)
                            else ""
                        ),
                    }
                ),
                {"tcpSocket": {"port": 8090}},
            )
        )
    return result


def video_storage(config):
    """Recorded cameras, retention minutes and raw/cache GiB."""
    staging = config.get("developer_feed", False)
    # Only cameras that send video: each one takes its own retention.
    cameras = (
        *(camera_ids(config) or [config["camera_id"]]),
        *(DEVELOPER_CAMERAS if staging else ()),
    )
    profile = config.get("video_retention", "20m" if staging else "24h")
    minutes, raw_gib, cache_gib = VIDEO_RETENTION_PROFILES[profile]
    # video-service has no byte cap of its own: budget raw video per
    # camera. Staging keeps k8s/video-service.yaml's shared 20m budget.
    if not staging or profile == "24h":
        raw_gib *= len(cameras)
    return cameras, minutes, raw_gib, cache_gib


def video_service(config):
    cameras, minutes, raw_gib, cache_gib = video_storage(config)
    result = workload(
        config,
        "video-service",
        50053,
        env(
            {
                "PART1_GRPC_ADDR": "part1:50051",
                "CAMERAS": ",".join(cameras),
                "RAW_RETENTION_MINUTES": minutes,
                "CLIP_CACHE_DIR": "/data/clip_cache",
            }
        ),
        {"tcpSocket": {"port": 50053}},
    )
    pod = result["spec"]["template"]["spec"]
    pod["volumes"] = [
        {"name": "raw-video", "emptyDir": {"sizeLimit": f"{raw_gib}Gi"}},
        {"name": "clip-cache", "emptyDir": {"sizeLimit": f"{cache_gib}Gi"}},
    ]
    container = pod["containers"][0]
    resources = container.setdefault(
        "resources", {"requests": {}, "limits": {}}
    )
    resources["requests"]["ephemeral-storage"] = f"{raw_gib + cache_gib}Gi"
    resources["limits"]["ephemeral-storage"] = f"{raw_gib + cache_gib + 1}Gi"
    container["volumeMounts"] = [
        {"name": "raw-video", "mountPath": "/data/raw_video"},
        {"name": "clip-cache", "mountPath": "/data/clip_cache"},
    ]
    return result


def dashboard(config, nginx, *, influx_reader_id=None, ai_revision=None):
    variables = {
        "INFLUXDB_URL": "http://influxdb:8086",
        "INFLUXDB_ORG": INFLUX_ORG,
        "INFLUXDB_BUCKET": INFLUX_BUCKET,
        "VIDEO_SERVICE_GRPC_ADDR": "video-service:50053",
        "CAMERA_SNAPSHOTS_ENABLED": "false",
    }
    if config.get("developer_feed"):
        variables["DASHBOARD_CAMERAS_JSON"] = json.dumps(
            [
                {
                    "id": camera,
                    "name": f"Developer camera {index}",
                    "location": "Developer computer",
                    "host": f"192.168.0.{89 + index}",
                    "stream_path": camera,
                    "camera_id": camera,
                }
                for index, camera in enumerate(DEVELOPER_CAMERAS, start=1)
            ]
        )
        if config.get("camera_snapshots", True):
            variables["CAMERA_SNAPSHOTS_ENABLED"] = "true"
            variables["CAMERA_SNAPSHOT_UPSTREAM"] = (
                "http://developer-receiver:8090"
            )
        # Zoom and focus from the dashboard (T1-21), as in
        # k8s/part3.yaml: on staging only the developer cameras follow
        # them, through the developer sender.
        variables["CAMERA_OPTICS_ENABLED"] = "true"
    elif config["cameras"]:
        # Every camera is listed, so each feed appears on its own.
        variables["DASHBOARD_CAMERAS_JSON"] = json.dumps(
            [
                {
                    "id": str(UUID(camera_id)),
                    "name": camera.get("name", f"Camera {index}"),
                    "camera_id": str(UUID(camera_id)),
                }
                for index, (camera, camera_id) in enumerate(
                    zip(config["cameras"], camera_ids(config)), start=1
                )
            ]
        )
        if camera_snapshots_enabled(config):
            variables["CAMERA_SNAPSHOTS_ENABLED"] = "true"
            variables["CAMERA_SNAPSHOT_UPSTREAM"] = (
                f"http://ingestion:{SNAPSHOT_PORT}"
            )
    secrets = [
        secret_env("DATABASE_URL", "PART3_DATABASE_URL"),
        secret_env(INFLUX_READER_TOKEN, secret=INFLUX_READER_SECRET),
    ]
    if config.get("course_managed"):
        ai_key = secret_env("AI_API_KEY", secret=PART3_AI_SECRET)
        ai_key["valueFrom"]["secretKeyRef"]["optional"] = True
        secrets.append(ai_key)
        variables.update(
            AI_PROVIDER="anthropic",
            AI_MODEL="claude-opus-5-5",
            AI_SUMMARY_MODEL="claude-sonnet-5-5",
            AI_BASELINE_MODEL="claude-sonnet-5-5",
            AI_TIMEOUT_SECONDS="100",
            CLAUDE_EFFORT="high",
            CLAUDE_FALLBACK="default",
        )
    part3 = workload(
        config,
        "part3",
        8000,
        secrets + env(variables),
        http_probe(8000),
    )
    annotations = {
        f"analytics-system/{key}": value
        for key, value in (
            ("influx-reader-id", influx_reader_id),
            ("part3-ai-revision", ai_revision),
        )
        if value is not None
    }
    if annotations:
        part3["spec"]["template"]["metadata"]["annotations"] = annotations
    frontend = workload(
        config, "frontend", 80, [], http_probe(8081, "/healthz")
    )
    frontend["spec"]["template"]["metadata"]["annotations"] = {
        "analytics-system/nginx-sha256": hashlib.sha256(
            nginx.encode()
        ).hexdigest()
    }
    pod = frontend["spec"]["template"]["spec"]
    pod["containers"][0].update(
        command=["sh", "-ec"],
        args=[
            "cp /customer/default.conf /etc/nginx/conf.d/default.conf; "
            "exec nginx -g 'daemon off;'"
        ],
        volumeMounts=[
            {"name": "nginx", "mountPath": "/customer", "readOnly": True}
        ],
    )
    pod["volumes"] = [
        {"name": "nginx", "configMap": {"name": "customer-nginx"}}
    ]
    if config["endpoint"]["login"] == "basic":
        pod["volumes"].append(
            {"name": "auth", "secret": {"secretName": "dashboard-login"}}
        )
        pod["containers"][0]["volumeMounts"].append(
            {"name": "auth", "mountPath": "/customer-auth", "readOnly": True}
        )
    part3_service = service("part3", 8000)
    part3_service["spec"]["ports"].append(
        {"name": "grpc", "port": 50052, "targetPort": 50052}
    )
    return [part3_service, part3, service("frontend", 80), frontend]


def job(config, name, container, volumes):
    if config.get("preloaded_images") and container["image"].startswith(
        LOCAL_IMAGES + "/"
    ):
        container = {**container, "imagePullPolicy": "Never"}
    return resource(
        "Job",
        name,
        {
            "backoffLimit": 0,
            "activeDeadlineSeconds": 600,
            "template": {
                "metadata": {"labels": LABEL.copy()},
                "spec": {
                    "restartPolicy": "Never",
                    "automountServiceAccountToken": False,
                    "nodeSelector": {
                        "kubernetes.io/os": "linux",
                        "kubernetes.io/arch": config.get(
                            "architecture", "amd64"
                        ),
                    },
                    "containers": [container],
                    "volumes": volumes,
                    **(
                        {
                            "imagePullSecrets": [
                                {"name": config["image_pull_secret"]}
                            ]
                        }
                        if config.get("image_pull_secret")
                        and (
                            name in ("demo-replay", "demo-zone", "demo-check")
                            or "architecture" in config
                        )
                        else {}
                    ),
                },
            },
        },
    )


def influx_reader_identity(namespace):
    name = INFLUX_READER_JOB
    group = "rbac.authorization.k8s.io"
    return (
        resource("ServiceAccount", name, automountServiceAccountToken=False),
        resource(
            "Role",
            name,
            rules=[
                {
                    "apiGroups": [""],
                    "resources": ["secrets"],
                    "resourceNames": [INFLUX_READER_SECRET],
                    "verbs": ["get", "patch"],
                }
            ],
        ),
        resource(
            "RoleBinding",
            name,
            roleRef={"kind": "Role", "name": name, "apiGroup": group},
            subjects=[
                {
                    "kind": "ServiceAccount",
                    "name": name,
                    "namespace": namespace,
                }
            ],
        ),
    )


def influx_reader_job(config, script, reader_id):
    item = job(
        config,
        INFLUX_READER_JOB,
        {
            "name": "reader",
            "image": config["images"]["ingestion"],
            "command": [
                "python",
                "-c",
                script,
                INFLUX_ORG,
                INFLUX_BUCKET,
                INFLUX_READER_DESCRIPTION,
                INFLUX_READER_SECRET,
                INFLUX_READER_ID,
                INFLUX_READER_TOKEN,
                reader_id,
            ],
            "env": [secret_env("INFLUX_ADMIN_TOKEN", "INFLUXDB_TOKEN")],
        },
        [],
    )
    pod = item["spec"]["template"]["spec"]
    pod.update(
        serviceAccountName=INFLUX_READER_JOB,
        automountServiceAccountToken=True,
        enableServiceLinks=False,
    )
    if config.get("image_pull_secret"):
        pod["imagePullSecrets"] = [{"name": config["image_pull_secret"]}]
    return item


def retained_volume_job(config, database, node):
    item = job(
        config,
        f"staging-check-{database}",
        {
            "name": "volume-check",
            "image": config["images"][database],
            "command": [
                "sh",
                "-ec",
                "test -r /retained; test -x /retained; "
                'if [ -e "$1" ] || [ -L "$1" ]; then echo occupied; '
                "else df -Pk /retained; fi",
                "sh",
                f"/retained/{COURSE_DATA_DIRECTORY}",
            ],
            "volumeMounts": [
                {"name": "data", "mountPath": "/retained", "readOnly": True}
            ],
        },
        [
            {
                "name": "data",
                "persistentVolumeClaim": {
                    "claimName": COURSE_CLAIMS[database],
                    "readOnly": True,
                },
            }
        ],
    )
    item["spec"]["template"]["spec"]["affinity"] = {
        "nodeAffinity": {
            "requiredDuringSchedulingIgnoredDuringExecution": {
                "nodeSelectorTerms": [
                    {
                        "matchFields": [
                            {
                                "key": "metadata.name",
                                "operator": "In",
                                "values": [node],
                            }
                        ]
                    }
                ]
            }
        }
    }
    return item


def setup_job(config):
    return job(
        config,
        "part3-db-setup",
        {
            "name": "setup",
            "image": config["images"]["postgres"],
            "command": ["sh", "/setup/part3-db-setup.sh"],
            "env": env({"PGHOST": "postgres"})
            + [
                secret_env("PGUSER", "POSTGRES_USER"),
                secret_env("PGPASSWORD", "POSTGRES_PASSWORD"),
                secret_env("PGDATABASE", "POSTGRES_DB"),
                secret_env("PART3_DB_PASSWORD"),
            ],
            "volumeMounts": [
                {"name": "setup", "mountPath": "/setup", "readOnly": True}
            ],
        },
        [{"name": "setup", "configMap": {"name": "part3-db-setup"}}],
    )


# The demo replay's camera gets the contract's zone first, since Part 2
# measures dwell only inside zones: demo_camera_job registers the
# camera and channel, demo_zone_job adds the zone
# (scripts/demo_zone.py).
def demo_camera_job(config):
    return job(
        config,
        "demo-camera",
        {
            "name": "camera",
            "image": config["images"]["postgres"],
            "command": [
                "psql",
                "--no-password",
                "--set=ON_ERROR_STOP=1",
                f"--set=camera_id={config['camera_id']}",
                # Part 2's TIMEZONE, as Part 2 stores it.
                f"--set=timezone={config['timezone']}",
                "--file=/demo-zone/demo-camera.sql",
            ],
            "env": env({"PGHOST": "postgres"})
            + [
                secret_env("PGUSER", "POSTGRES_USER"),
                secret_env("PGPASSWORD", "POSTGRES_PASSWORD"),
                secret_env("PGDATABASE", "POSTGRES_DB"),
            ],
            "volumeMounts": [
                {
                    "name": "demo-zone",
                    "mountPath": "/demo-zone",
                    "readOnly": True,
                }
            ],
        },
        [{"name": "demo-zone", "configMap": {"name": "demo-zone"}}],
    )


def demo_zone_job(config):
    return job(
        config,
        "demo-zone",
        {
            "name": "zone",
            "image": config["images"]["part3"],
            "command": [
                "python",
                "/demo-zone/demo_zone.py",
                "--expectations",
                "/demo-zone/expectations.json",
                "--camera-id",
                config["camera_id"],
            ],
            "env": [secret_env("DATABASE_URL", "PART3_DATABASE_URL")],
            "volumeMounts": [
                {
                    "name": "demo-zone",
                    "mountPath": "/demo-zone",
                    "readOnly": True,
                }
            ],
        },
        [{"name": "demo-zone", "configMap": {"name": "demo-zone"}}],
    )


def replay_job(config, run_id):
    return job(
        config,
        "demo-replay",
        {
            "name": "replay",
            "image": config["images"]["ingestion"],
            "env": env(
                {
                    "PART1_GRPC_HOST": "part1",
                    "PART1_GRPC_PORT": "50051",
                    "DEMO_METADATA_FILE": "/demo/metadata.json",
                    "DEMO_REPLAY_REPORT": "-",
                    # Part 1 finds the demo zone by this camera's ID.
                    "CAMERA_ID": config["camera_id"],
                    "DEMO_REPLAY_RUN_ID": run_id,
                }
            ),
            "volumeMounts": [
                {"name": "demo", "mountPath": "/demo", "readOnly": True}
            ],
        },
        [{"name": "demo", "configMap": {"name": "demo-metadata"}}],
    )


# Setup checks the demo replay and then removes its data
# (customer_install.smoke_demo). Jobs, not kubectl exec, as everywhere
# else: their logs are the result.
def demo_check_job(config, url):
    return job(
        config,
        "demo-check",
        {
            "name": "check",
            "image": config["images"]["part3"],
            # A mismatch is a result in the log, not a failed Job.
            "command": [
                "sh",
                "-c",
                "python /demo-check/validate_demo.py "
                "--expectations /demo-check/expectations.json "
                "--report /demo-check/report.json "
                "--metadata /demo/metadata.json "
                '--output /tmp/demo-check --anomalies-url "$1" || true',
                "sh",
                url,
            ],
            "volumeMounts": [
                {
                    "name": "demo-check",
                    "mountPath": "/demo-check",
                    "readOnly": True,
                },
                {"name": "demo", "mountPath": "/demo", "readOnly": True},
            ],
        },
        [
            {"name": "demo-check", "configMap": {"name": "demo-check"}},
            {"name": "demo", "configMap": {"name": "demo-metadata"}},
        ],
    )


def demo_remove_influx_job(config, start, stop, predicates):
    return job(
        config,
        "demo-remove-influx",
        {
            "name": "remove",
            "image": config["images"]["influxdb"],
            "command": [
                "sh",
                "-ec",
                "start=$1 stop=$2; shift 2; for predicate; do "
                "influx delete --host http://influxdb:8086 "
                f"--org {INFLUX_ORG} --bucket {INFLUX_BUCKET} "
                '--start "$start" --stop "$stop" --predicate "$predicate"; '
                "done",
                "sh",
                start,
                stop,
                *predicates,
            ],
            "env": [secret_env("INFLUX_TOKEN", "INFLUXDB_TOKEN")],
        },
        [],
    )


def demo_remove_job(config, run_id, since, until, zone_name):
    return job(
        config,
        "demo-remove",
        {
            "name": "remove",
            "image": config["images"]["postgres"],
            "command": [
                "psql",
                "--no-password",
                "--quiet",
                "--tuples-only",
                "--no-align",
                "--set=ON_ERROR_STOP=1",
                f"--set=camera_id={config['camera_id']}",
                f"--set=run_id={run_id}",
                f"--set=since={since}",
                f"--set=until={until}",
                f"--set=zone_name={zone_name}",
                "--file=/demo-remove/demo-remove.sql",
            ],
            "env": env({"PGHOST": "postgres"})
            + [
                secret_env("PGUSER", "POSTGRES_USER"),
                secret_env("PGPASSWORD", "POSTGRES_PASSWORD"),
                secret_env("PGDATABASE", "POSTGRES_DB"),
            ],
            "volumeMounts": [
                {
                    "name": "demo-remove",
                    "mountPath": "/demo-remove",
                    "readOnly": True,
                }
            ],
        },
        [{"name": "demo-remove", "configMap": {"name": "demo-remove"}}],
    )


def snapshot_network_policy():
    return resource(
        "NetworkPolicy",
        "ingestion-snapshots",
        {
            "podSelector": {"matchLabels": {"app": "ingestion"}},
            "policyTypes": ["Ingress"],
            "ingress": [
                {
                    "from": [
                        {
                            "podSelector": {
                                "matchLabels": {"app": "part3", **LABEL}
                            }
                        }
                    ],
                    "ports": [{"protocol": "TCP", "port": SNAPSHOT_PORT}],
                }
            ],
        },
    )


def ingestion(config):
    snapshots = camera_snapshots_enabled(config)
    result = workload(
        config,
        "ingestion",
        SNAPSHOT_PORT,
        [secret_env("CAMERAS_JSON", secret="camera-credentials")]
        + env(
            {
                "PART1_GRPC_HOST": "part1",
                "PART1_GRPC_PORT": "50051",
                "ENABLE_VIDEO_STREAM": "true",
                "CAMERA_SNAPSHOTS_ENABLED": str(snapshots).lower(),
            }
        ),
        {"tcpSocket": {"port": SNAPSHOT_PORT}} if snapshots else None,
    )
    pod = result["spec"]["template"]["spec"]
    container = pod["containers"][0]
    if camera_ca_file(config):
        pod["volumes"] = [
            {"name": "camera-ca", "configMap": {"name": CAMERA_CA_CONFIGMAP}}
        ]
        container["volumeMounts"] = [
            {
                "name": "camera-ca",
                "mountPath": CAMERA_CA_PATH,
                "readOnly": True,
            }
        ]
        container["env"].extend(
            env({"CAMERA_CA_CERT": f"{CAMERA_CA_PATH}/ca.pem"})
        )
    if not snapshots:
        container.pop("ports")
    return result
