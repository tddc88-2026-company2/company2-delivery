# Part 3: dashboard API

FastAPI reads baselines and anomalies from PostgreSQL using a restricted database
login. Saving and unsaving anomalies is supported. The frontend proxies API
requests under `/api/`; backend routes themselves have no `/api` prefix.

| Method | Backend route | Purpose |
|---|---|---|
| GET | `/health` | Startup health |
| GET | `/anomalies` | List anomalies |
| GET | `/anomalies/hourly-counts` | Hourly counts |
| PUT / DELETE | `/anomalies/{id}/saved` | Save / unsave |
| GET | `/baselines` | List baselines |
| WS | `/ws/anomalies` | New anomaly notifications |

When the installer enables camera snapshots, Part 3 reads the latest verified
JPEG from ingestion. The dashboard requests the URL advertised by `/api/cameras`.

See [build and test instructions](../../BUILD.md) and
[customer installation](../../scripts/CUSTOMER_INSTALL.md).
