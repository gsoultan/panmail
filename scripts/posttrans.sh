#!/bin/bash
# rpm %posttrans: runs after the whole transaction, including the old package's
# %preun and %postun, which on an upgrade run after the new package's %post.
# %post leaves a note when the transaction is an upgrade.
pending=/run/panmail/upgrade-pending
if [ -f "$pending" ]; then
    from_old_prerm=$(cat "$pending")
    rm -f "$pending"
    if [ -d /run/systemd/system ]; then
        systemctl daemon-reload || true
        /usr/lib/panmail/restart-after-upgrade "$from_old_prerm" || true
    fi
fi
exit 0
