#!/bin/sh
# Brings the demo stack to the state of the live demo: everything healthy, then the queue restarts
# slowly (starting for 10 minutes) so that api turns unhealthy. Needs only busybox.
set -e
cd "$(dirname "$0")"
date +%s > web/stamp     # a new build cache key: the rebuild really builds
QUEUE_DELAY=0 docker compose up -d --build --wait
QUEUE_DELAY=600 docker compose up -d --force-recreate --no-deps queue
echo "ready: api turns unhealthy in about 10 s"
