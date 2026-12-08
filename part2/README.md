# Part 2: baselines and anomaly detection

Reads processed observations, calculates contextual baselines and persists
anomalies in PostgreSQL. Database migrations are embedded in this service.
Normal operation needs suitable historical observations; synthetic demo
baselines are enabled only during the explicit replay workflow.

See [build and test instructions](../BUILD.md),
[synthetic demonstration](../demo/README.md) and
[customer installation](../scripts/CUSTOMER_INSTALL.md).
