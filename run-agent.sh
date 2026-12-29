#!/usr/bin/env bash
set -euo pipefail

# Điền thông tin server altttare của bạn vào đây:
RELAY_ADDR="${RELAY_ADDR:-IP_ALTTTARE:PORT_ALTTTARE}"
LOCAL_TARGET="${LOCAL_TARGET:-127.0.0.1:2022}"
TUNNEL_TOKEN="${TUNNEL_TOKEN:-change-this-secret-token}"

exec go run main.go -mode=agent -relay="$RELAY_ADDR" -local="$LOCAL_TARGET" -token="$TUNNEL_TOKEN"
