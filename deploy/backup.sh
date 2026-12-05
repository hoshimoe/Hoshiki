#!/bin/sh
set -eu
umask 077

backup_root=/var/lib/hoshiki/backups
backup_name=$(date -u +%Y%m%dT%H%M%SZ)
destination="$backup_root/$backup_name"
install -d -m 0700 -o hoshiki -g hoshiki "$backup_root"

was_active=0
if systemctl is-active --quiet hoshiki; then
    was_active=1
    systemctl stop hoshiki
fi
restore_service() {
    if [ "$was_active" -eq 1 ]; then
        systemctl start hoshiki
    fi
}
trap restore_service EXIT INT TERM

secrets_file=/etc/hoshiki/secrets.yaml
if [ -f "$secrets_file" ]; then
    runuser -u hoshiki -- /opt/hoshiki/hoshiki backup \
        --config /etc/hoshiki/config.yaml --secrets "$secrets_file" --output "$destination"
else
    runuser -u hoshiki -- /opt/hoshiki/hoshiki backup \
        --config /etc/hoshiki/config.yaml --output "$destination"
fi
runuser -u hoshiki -- /opt/hoshiki/hoshiki restore \
    --source "$destination" --output "$destination/restore-check"

# The restored copy is disposable verification data, wholly within this backup.
resolved=$(realpath "$destination/restore-check")
case "$resolved" in
    /var/lib/hoshiki/backups/*/restore-check) rm -rf -- "$resolved" ;;
    *) exit 1 ;;
esac
printf '%s\n' "$backup_name" > "$backup_root/last-success"
chown hoshiki:hoshiki "$backup_root/last-success"
