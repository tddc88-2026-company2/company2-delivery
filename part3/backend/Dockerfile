# Pinned to Python 3.11.18, whose license notices are reviewed in
# delivery/license-notices/binary/python/3.11.18/. Change both
# together, also in ingestion/Dockerfile.
FROM python:3.11-slim@sha256:7032841967d07aa3353905945dc186901c89b6b319c61425f4439f677a4a8a34

WORKDIR /app

# Install ffmpeg for video transmuxing (H.264 Annex B to fMP4)
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg \
    && rm -rf /var/lib/apt/lists/*

COPY requirements.txt requirements.lock ./
# pip, setuptools and wheel come from the base image and stay: uninstalling
# them hides them from the license audit but leaves them in the delivered
# layers. requirements.lock holds the reviewed versions.
RUN pip install --no-cache-dir -r requirements.txt -c requirements.lock

COPY . .

ENV PYTHONUNBUFFERED=1

EXPOSE 8000 50052

CMD ["uvicorn", "main:app", "--host", "0.0.0.0", "--port", "8000"]
