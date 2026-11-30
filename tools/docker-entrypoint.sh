#!/bin/sh
set -eu

# A host bind mount hides the directories created in the image. Re-create only the
# app-owned parents, then drop privileges before any app or AI process starts.
mkdir -p /data/home/.claude /data/tools/bin /data/work
chown 1000:1000 /data /data/home /data/home/.claude /data/tools /data/tools/bin /data/work

if [ "$#" -eq 0 ] || [ "${1#-}" != "$1" ]; then
  set -- sparecycles "$@"
fi
exec gosu spare env HOME=/data/home USER=spare LOGNAME=spare "$@"
