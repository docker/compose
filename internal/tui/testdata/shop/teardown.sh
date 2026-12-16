#!/bin/sh
cd "$(dirname "$0")" && docker compose down -v --remove-orphans
