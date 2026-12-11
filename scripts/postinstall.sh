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

# Reload systemd
if [ -d /run/systemd/system ]; then
    systemctl daemon-reload
    # One-click and automatic updates from the console. Enabled the first
    # time a package that ships the unit is installed -- a fresh install, or
    # the upgrade that introduces it -- and never again, so an operator who
    # turned it off keeps it off across later upgrades. The marker is how the
    # two are told apart.
    marker=/var/lib/panmail/update/.update-unit-installed
    if [ ! -e "$marker" ]; then
        systemctl enable --now panmail-update.path || true
        touch "$marker"
    fi
fi

exit 0
