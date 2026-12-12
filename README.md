<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="part3/frontend/img/logo-dark.svg">
    <img src="part3/frontend/img/logo-light.svg" alt="Anomalytics" width="420">
  </picture>
</p>

# Anomalytics: Camera Analytics

Anomalytics learns what is normal for each camera and shows you what is not.
It reads the metadata a network camera already produces (objects, their
positions and movement, and the camera's own health), builds a baseline per
camera, zone and time of day, and flags behaviour that departs from it. Each
anomaly comes with a short video clip, so you can see what happened.

## What you get

- **Anomaly dashboard.** Browse anomalies by camera and day, watch the clip,
  and save the ones worth keeping.
- **Baselines and statistics.** See what each camera has learned as normal,
  and how activity changes over the day.
- **Event log.** Every detected event, by camera and time.
- **Camera health.** Snapshots and status for each connected camera.
- **Camera-free demo.** A synthetic replay checks a new installation end to
  end without a camera.

## How it works

```mermaid
flowchart LR
    C["Camera<br/>metadata + video"] --> I["ingestion"]
    I --> P1["Part 1<br/>observations"]
    P1 --> P2["Part 2<br/>baselines and anomalies"]
    P1 --> V["video-service<br/>rolling clip buffer"]
    P2 --> B["Part 3 API"]
    V --> B
    B --> F["Dashboard"]
```

| Service | Role |
|---|---|
| [ingestion](ingestion/README.md) | Reads camera metadata and video, or replays the synthetic demo |
| [Part 1](part1/README.md) | Turns metadata into observations and events |
| [Part 2](part2/README.md) | Learns baselines and detects anomalies |
| [video-service](video-service/README.md) | Keeps recent video and cuts MP4 clips of anomalies |
| [Part 3 API](part3/backend/README.md) and [dashboard](part3/frontend/README.md) | Serve the web interface over HTTPS |

Everything runs on a single Kubernetes (K3s) node: a dedicated Ubuntu host, or
a managed VM on a Linux or macOS workstation.

## Get started

1. Pick a release on the **Releases** page.
2. Follow the [runbook](RUNBOOK.md) to download, verify and install it.

## Every release is traceable

Each release is a source snapshot with prebuilt images. `release-inventory.json`
records the original commit and the exact image digests. `third-party/` holds
the image SBOMs, collected notices and their review status. See the
[release notes](RELEASE_NOTES.md) for supported configurations and known limits,
and the [build guide](BUILD.md) to build the images yourself.

## License

The project-owned application code is licensed under [MIT](LICENSE). See the
[third-party notices](THIRD_PARTY_NOTICES.md) for redistribution information.
