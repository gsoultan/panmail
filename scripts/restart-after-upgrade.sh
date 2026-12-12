#!/bin/bash
# Brings panmail back up on the new version after a package upgrade. Run by the
# deb postinst and the rpm %posttrans, never on a fresh install (there is no
# configuration yet) or a removal.
#
#   $1  "1" when the package being replaced is panmail 2.2.6 or older, whose
#       prerm stopped and disabled the service on every upgrade.
#
# Without this, upgrading with apt, dpkg or rpm left the old binary running
# (2.2.7 and later), or left the gateway stopped and disabled so it did not
# come back until someone started it (2.2.6 and older).
set -u

if [ "${1:-}" = "1" ]; then
    # The old prerm turned the service off; it was running before the upgrade
    # in every case that matters, so turn it back on.
    systemctl enable panmail || true
    systemctl restart panmail || true
else
    # Respect an operator who stopped it: restart only a running service, so
    # the new binary is the one serving.
    systemctl try-restart panmail || true
fi
exit 0
