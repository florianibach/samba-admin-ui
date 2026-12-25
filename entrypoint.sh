#!/usr/bin/env bash
set -euo pipefail

export SMB_CONF="${SMB_CONF:-/etc/samba/smb.conf}"
export HTTP_ADDR="${HTTP_ADDR:-:8080}"
UI_SHARES_INDEX="${UI_SHARES_INDEX:-/etc/samba/shares.d/ui/shares.conf}"

# Create a minimal smb.conf if none exists yet
if [[ -e "$SMB_CONF" && ! -f "$SMB_CONF" ]]; then
  printf 'SMB_CONF must be a regular file: %s\n' "$SMB_CONF" >&2
  exit 1
fi
if [[ ! -f "$SMB_CONF" ]]; then
  mkdir -p "$(dirname "$SMB_CONF")"
  cat > "$SMB_CONF" <<EOF
[global]
  workgroup = WORKGROUP
  server role = standalone server
  map to guest = never
  log file = /var/log/samba/log.%m
  logging = file
  max log size = 1000
  smb ports = 445 139
  disable netbios = no
  server min protocol = SMB2
  include = $UI_SHARES_INDEX
EOF
fi

# Also ensure samba lib exists (volume is mounted)
mkdir -p /var/lib/samba/private /var/lib/samba/printers
chmod 0700 /var/lib/samba/private


# Start Samba daemons in background
mkdir -p /run/samba /var/log/samba
testparm -s "$SMB_CONF" >/dev/null
pids=()
cleanup() {
  if ((${#pids[@]})); then
    kill -TERM "${pids[@]}" 2>/dev/null || true
    wait "${pids[@]}" 2>/dev/null || true
  fi
}
trap cleanup EXIT
trap 'exit 143' TERM
trap 'exit 130' INT
smbd -F --no-process-group --configfile="$SMB_CONF" &
pids+=("$!")
if [[ "${ENABLE_NMBD:-true}" == true ]]; then
  nmbd -F --no-process-group --configfile="$SMB_CONF" &
  pids+=("$!")
fi

# Start UI (foreground)
/app/samba-admin-ui &
pids+=("$!")
status=0
wait -n "${pids[@]}" || status=$?
printf 'A Samba/UI process exited (status %s); stopping container\n' "$status" >&2
if ((status == 0)); then status=1; fi
exit "$status"
