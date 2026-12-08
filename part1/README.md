# Part 1: metadata processing

Receives metadata through gRPC, tracks observations and writes features and events
to InfluxDB. Build from the release root with `--build-arg PROTO_SOURCE=bundled`
to use the protocol modules bundled in this release. `scripts/customer_build.py`
sets this for you.

See [build and test instructions](../BUILD.md) and
[customer installation](../scripts/CUSTOMER_INSTALL.md).
