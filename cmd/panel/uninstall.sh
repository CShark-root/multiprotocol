#!/usr/bin/env bash
# Also embedded in "panel uninstall". Keep all destructive steps inside main
# so a partial download piped into bash cannot start removal.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin
die() { echo "$*" >&2; exit 1; }

main() {
  local purge=0 answer unit file state fragment account proc exe tables family table
  local units=(panel-update.path panel-update.service panel.service panel-agent.service panel-net.service panel-amnezia.service)
  local dir=/etc/systemd/system
  if (( $# == 1 )) && [[ $1 == --purge ]]; then
    purge=1
  elif (( $# )); then
    die "Usage: sudo panel uninstall [--purge]"
  fi
  (( EUID == 0 )) || die "Run as root."
  [[ -d /run/systemd/system ]] || die "This command requires systemd."
  for file in /usr/local/bin/panel /usr/local/lib/panel /var/lib/panel /var/lib/panel-amnezia; do
    [[ ! -L $file ]] || die "Unexpected symlink: $file"
  done
  # Refuse unrelated units with generic names, including vendor packages.
  for unit in "${units[@]}"; do
    file=$dir/$unit
    fragment=$(systemctl show -p FragmentPath --value "$unit")
    [[ -z $fragment || $fragment == "$file" ]] || die "Unexpected unit: $fragment"
    [[ ! -L $file ]] || die "Unexpected symlink: $file"
    [[ -e $file ]] || continue
    case $unit in
      panel-update.path) grep -Fxq 'PathExists=/var/lib/panel/update-request' "$file" ;;
      panel-update.service) grep -Fxq 'ExecStart=/usr/local/lib/panel/panel-update.sh' "$file" ;;
      *) grep -q '^ExecStart=/usr/local/bin/panel ' "$file" ;;
    esac || die "Unrecognized unit: $file"
  done
  account=$(getent passwd panel || true)
  if [[ -n $account && $account != panel:*:/var/lib/panel:/usr/sbin/nologin ]]; then
    die "Unexpected panel account. Check its home and shell."
  fi
  if [[ -e /usr/local/bin/panel && ! -f $dir/panel.service && ! -f /usr/local/lib/panel/panel-update.sh ]]; then
    die "Cannot identify /usr/local/bin/panel as MultiProtocol."
  fi
  if (( purge )); then
    echo "This permanently deletes /var/lib/panel and /var/lib/panel-amnezia (including backups) and the panel account." >&2
    read -r -p "Type PURGE to continue: " answer </dev/tty || die "Confirmation required."
    [[ $answer == PURGE ]] || die "Cancelled."
  fi

  echo "Stopping MultiProtocol on this host..."
  for unit in "${units[@]}"; do
    state=$(systemctl show -p ActiveState --value "$unit")
    case $state in
      inactive|failed) ;;
      *) systemctl stop "$unit" ;;
    esac
    state=$(systemctl show -p ActiveState --value "$unit")
    [[ $state == inactive || $state == failed ]] || die "$unit is still $state"
  done
  for proc in /proc/[0-9]*/exe; do
    exe=$(readlink "$proc") || continue
    case $exe in
      /usr/local/bin/panel|'/usr/local/bin/panel (deleted)')
        [[ $proc == /proc/$PPID/exe ]] || die "Stop remaining panel process: $proc" ;;
    esac
  done
  for unit in "${units[@]}"; do
    if [[ -f $dir/$unit && $unit != panel-update.service ]]; then
      systemctl disable "$unit"
    fi
    rm -f -- "$dir/multi-user.target.wants/$unit" "$dir/$unit"
  done
  systemctl daemon-reload

  if command -v nft >/dev/null; then
    tables=$(nft list tables)
    for table in 'inet panel_hop' 'inet panel_speed' 'netdev panel_speed'; do
      if grep -Fxq "table $table" <<<"$tables"; then
        read -r family table <<<"$table"
        nft delete table "$family" "$table"
      fi
    done
  else
    echo "Warning: nft unavailable, could not check firewall tables." >&2
  fi
  rm -f -- /etc/sysctl.d/{90-panel,99-zz-panel}.conf /etc/modules-load.d/panel-bbr.conf \
    /etc/polkit-1/localauthority/50-local.d/50-panel-reboot.pkla /etc/polkit-1/rules.d/50-panel-reboot.rules
  rm -rf --one-file-system -- /usr/local/lib/panel
  if (( purge )); then
    rm -rf --one-file-system -- /var/lib/panel /var/lib/panel-amnezia
    if [[ -n $account ]]; then userdel panel; fi
  else
    echo "Kept data, keys, backups and the panel account."
  fi
  rm -f -- /usr/local/bin/panel
  echo "MultiProtocol removed. Running kernel settings may persist until reboot."
}

main "$@"
