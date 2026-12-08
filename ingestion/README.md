# Ingestion: camera metadata and replay

Translates supported camera WebSocket metadata into Part 1 gRPC observations.
The customer installer supports one configured camera identity, or an explicit
camera-free synthetic replay. Protocol identifiers and camera API paths retain
their exact vendor spelling for interoperability.

Provide camera credentials through the generated private installer configuration;
no camera credentials are distributed with this source. Verify network access,
firmware, channel settings and certificate trust during live-camera acceptance.
The installer does not configure video streaming or MediaMTX.

See [customer installation](../scripts/CUSTOMER_INSTALL.md),
[synthetic demonstration](../demo/README.md) and
[build and test instructions](../BUILD.md).

Live ingestion rejects missing credentials and malformed camera configuration.
TLS certificate verification defaults to enabled. Synthetic replay does not
require live-camera settings or credentials.
