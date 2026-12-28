#!/bin/sh
set -eu
# Em upgrade ($1 = "upgrade" no deb ou >= 1 no rpm), não desabilita o serviço.
if [ "${1:-0}" = "remove" ] || [ "${1:-0}" = "0" ]; then
  if command -v systemctl >/dev/null 2>&1; then
    systemctl disable --now discovery-agent >/dev/null 2>&1 || true
  fi
fi
