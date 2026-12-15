#!/bin/sh
# Updates the running app to the latest image. GitHub Actions runs it over SSH
# after each build (README, "Automatic updates"); it also works by hand.
set -eu
cd "$(dirname "$0")"
git pull --ff-only
docker compose pull
docker compose up -d --no-build
docker image prune -f
