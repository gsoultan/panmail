#!/bin/bash
set -e

# Stop and disable the service only when the package is being removed.
#
# This script also runs on every upgrade -- dpkg passes "upgrade", rpm passes 1
# -- and disabling there left an upgraded gateway that did not come back after
# the next reboot. On upgrade the new package's files replace the old ones and
# the service is restarted by whoever ran the upgrade (panmail self-update does
# it itself).
case "$1" in
    remove|purge|0)
        if [ -d /run/systemd/system ]; then
            systemctl stop panmail-update.path || true
            systemctl disable panmail-update.path || true
            systemctl stop panmail || true
            systemctl disable panmail || true
        fi
        ;;
esac

exit 0
