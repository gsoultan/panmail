#!/bin/bash
set -e

# Create panmail user if it doesn't exist
if ! id "panmail" &>/dev/null; then
    useradd --system --user-group --home-dir /var/lib/panmail --create-home panmail
fi

# Ensure config directory exists
mkdir -p /etc/panmail
chown -R panmail:panmail /etc/panmail
chmod 755 /etc/panmail

# Ensure log directory exists
mkdir -p /var/log/panmail
chown -R panmail:panmail /var/log/panmail
chmod 755 /var/log/panmail

# Ensure working directory exists
mkdir -p /var/lib/panmail
chown -R panmail:panmail /var/lib/panmail
chmod 755 /var/lib/panmail

# Where the console asks for an update. Owned by panmail, which writes the
# request; panmail-update.path watches it and runs the install as root.
mkdir -p /var/lib/panmail/update
chown panmail:panmail /var/lib/panmail/update
chmod 750 /var/lib/panmail/update

# Is this an upgrade? dpkg runs "postinst configure <old-version>" (empty on a
# fresh install); rpm runs %post with the number of installed copies, 2 or
# more on an upgrade.
upgrade=
case "$1" in
    configure) [ -n "$2" ] && upgrade=deb ;;
    [0-9]*) [ "$1" -ge 2 ] && upgrade=rpm ;;
esac

# Written by panmail 2.2.7 and later. On an upgrade, its absence means the
# package being replaced is 2.2.6 or older, whose prerm stopped and disabled
# panmail on every upgrade.
marker=/var/lib/panmail/update/.update-unit-installed
from_old_prerm=
if [ -n "$upgrade" ] && [ ! -e "$marker" ]; then
    from_old_prerm=1
fi

# Reload systemd
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload
    # One-click and automatic updates from the console. Enabled the first
    # time a package that ships the unit is installed -- a fresh install, or
    # the upgrade that introduces it -- and never again, so an operator who
    # turned it off keeps it off across later upgrades. The marker is how the
    # two are told apart.
    if [ ! -e "$marker" ]; then
        systemctl enable --now panmail-update.path || true
        touch "$marker"
    fi

    case "$upgrade" in
        deb)
            /usr/lib/panmail/restart-after-upgrade "$from_old_prerm" || true
            ;;
        rpm)
            # rpm runs the old package's %preun after this script, and a
            # 2.2.6 or older one stops and disables panmail there. Leave the
            # restart to %posttrans, which runs once the old package is gone.
            mkdir -p /run/panmail
            echo "$from_old_prerm" > /run/panmail/upgrade-pending
            ;;
    esac
fi

exit 0
