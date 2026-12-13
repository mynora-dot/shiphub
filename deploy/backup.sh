#!/bin/sh
set -eu
umask 077

# Invokes SQLite online backup, streams tar+gzip through AES-256-GCM, and
# optionally uploads the encrypted archive to the configured backup provider.
exec "${SHIPHUB_BIN:-/app/shiphub}" backup
