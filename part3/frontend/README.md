# Dashboard frontend

Static HTML, CSS and JavaScript modules served by nginx; no frontend compilation
step is required. Routes include `/startpage`, `/saved`, `/event-log` and
`/cameras`. The same-origin `/api/` proxy serves HTTP and WebSocket traffic.

The customer installer mounts `scripts/customer-nginx.conf` and overrides the
image's original startup command. Open the HTTPS endpoint printed by the installer. Its login setting applies to the dashboard, API and WebSocket.

With camera snapshots enabled in the installer, Cameras and **Zones & Lines**
show the latest JPEG from the configured camera.
Serve the application over HTTPS; opening `index.html` as a local file is unsupported.

See [customer installation](../../scripts/CUSTOMER_INSTALL.md),
[synthetic demonstration](../../demo/README.md) and
[build and test instructions](../../BUILD.md).
