#!/bin/sh
set -eu

if [ "${1:-}" = "serve" ] && [ "${SEARCH_BOOTSTRAP:-0}" = "1" ]; then
  keys="$(search-engine --format json auth list)"
  if [ "$keys" = "[]" ]; then
    umask 077
    search-engine auth create "Container bootstrap" > /run/search/bootstrap.key
  fi
fi

exec search-engine "$@"
