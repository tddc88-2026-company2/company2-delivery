# Video service

Receives the camera's H.264 video from Part 1, keeps it as rolling segments
and streams MP4 clips of anomalies to the dashboard. The buffer size follows the installation's
[video retention profile](../scripts/CUSTOMER_INSTALL.md#video-retention) and
is cleared when the video-service pod is replaced. A clip is available only
when the buffer covers its whole time range without a gap. Build from the
release root with `--build-arg PROTO_SOURCE=bundled` to use the protocol
modules bundled in this release. `scripts/customer_build.py` sets this for you.

See [build and test instructions](../BUILD.md) and
[customer installation](../scripts/CUSTOMER_INSTALL.md).
