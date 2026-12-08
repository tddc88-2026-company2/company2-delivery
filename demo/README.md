# Synthetic camera-free demonstration

`metadata.json` is the synthetic replay fixture. It is generated from
`scenarios.json`; no customer recording is included. Protocol identifiers retain
the exact camera API spelling required by the application.

Setup on a dedicated host or a managed VM replays this demo once to check the
new installation, compares its anomalies with `expectations.json` and then
removes the demo data, so the dashboard starts empty.

To replay it by hand and keep its data, run the replay command for your
destination in
[the installation guide](../scripts/CUSTOMER_INSTALL.md#camera-free-demo).

The command saves a unique `replay-report-*.json` file in the current directory,
containing the original track mapping, timestamps and fixture checksum. Keep it
with your verification evidence; it is not reconstructed from database results.

Replay appends fresh track identities, temporarily enables synthetic demo
baselines and restores normal processing afterwards. It does not erase existing
data. Do not run replay against live ingestion or concurrently with deployment.
Dwell is measured only inside zones, so replay first adds `Demo zone` from
`expectations.json` to your configured camera, keeping its other zones; a later
replay reuses it. The results belong to that camera, not to the demo camera ID
in `expectations.json`.

`expectations.json` is the reviewed acceptance contract for expected features,
events, anomalies and baseline contexts. Counts apply to one replay on an empty
test installation; existing data and repeated replays increase totals. Demo
baselines have zero historical samples and do not represent learned behaviour.

For anomaly clips with stored track positions, the dashboard draws boxes over
the video. The installer provisions the read-only `part3-influxdb-reader`
Secret and retains it on uninstall unless you delete the database data.

For source development, regenerate or check the fixture from the release root:

```sh
python3 demo/generate.py
python3 demo/generate.py --check
```

Review changes to expectations independently of detector output. Successful
replay means messages were sent; verify stored results and the browser separately.
The release notes state which verification has actually been completed.
