# Updates

Panmail checks GitHub for newer releases and, where the server allows it,
installs them. Everything here is in `internal/update`.

## What an administrator sees

- **About** (any signed-in user): version, description, license, copyright,
  and how this copy was installed.
- **Updates** on the About page (Super Administrator): the latest release, its
  notes, **Check for updates**, and **Install update** where the server can
  install it. Elsewhere it shows the command to run instead.
- **Settings > Updates > Install updates**: *manually* (the default: a check
  finds a release and an administrator clicks to install it) or
  *automatically* (a release is installed as soon as a check finds it).
- A line under the version in the sidebar when an update is available.

## How a check works

Each gateway asks `api.github.com/repos/gsoultan/panmail/releases/latest`
once a minute or two after boot and then every `--update-check-interval`
(6 hours by default). Drafts and pre-releases are ignored. The request carries
no credentials; GitHub allows 60 unauthenticated requests an hour per address.
`--update-check=false` turns checks off entirely, and the About page says so.

## How an install works

Only servers installed from the .deb or .rpm package can install updates from
the console, because only there does Panmail know how the binary got there and
how to restart it.

The gateway runs as the `panmail` user and cannot replace `/usr/bin/panmail`,
which root owns. So the two halves are split:

1. **The gateway** writes the version to `/var/lib/panmail/update/request`. It
   does this when an administrator clicks **Install update**, or after a check
   in automatic mode.
2. **`panmail-update.path`** (root, systemd) sees the file and starts
   **`panmail-update.service`**, which runs
   `panmail self-update --request ... --status /run/panmail-update/status.json`.
3. **`panmail self-update`** trusts nothing about the request but the version
   string. It refuses anything that is not newer than what is installed, or is
   not a published, non-prerelease GitHub release. It downloads the package for
   this architecture and checks its SHA-256 against the release's
   `checksums.txt`. It also downloads and checks the *current* version's
   package, so it can roll back without depending on the network.
4. It installs the package (`dpkg -i` or `rpm -U`), restarts `panmail` and
   waits for it to stay active for 20 seconds. If the service does not stay up
   within 90 seconds, it reinstalls the previous package and restarts that.
5. Progress goes to `/run/panmail-update/status.json`, which the About page
   polls while an install runs. A release that was rolled back is not retried
   automatically; an administrator can still click to try it again.

Logs: `journalctl -u panmail-update`.

To keep the console from installing anything on a server:

```sh
sudo systemctl disable --now panmail-update.path
```

Checks and the About page keep working, and the page says why there is no
button.

## Upgrading the package by hand

`sudo apt install ./panmail_X_amd64.deb`, `sudo dpkg -i ...` and
`sudo rpm -U ...` restart a running `panmail` onto the new version; a gateway
you stopped stays stopped. Packages up to 2.2.6 stopped and disabled `panmail`
on every upgrade, so the upgrade away from one of them enables and starts it
again. If an older upgrade already left it disabled (`systemctl status panmail`
says `disabled`), turn it back on once:

```sh
sudo systemctl enable --now panmail
```

## Other installs

| Installed as | Update with |
| :--- | :--- |
| Release tarball or a built binary | `sudo panmail self-update --version X` replaces the binary in place, keeps the old one as `panmail.previous`, and asks you to restart Panmail. |
| Docker | Build or pull the new version's image and recreate the container. The page shows the `docker build` command for the tag. |
| Kubernetes | Point the Deployment at the new image (`kubectl set image ...`). |

How the install was detected is shown on the About page; override it with
`--install-method` (`deb`, `rpm`, `docker`, `kubernetes`, `binary`).

## What the checksum does and does not prove

`checksums.txt` is published by the same release job as the packages, and both
are fetched over TLS from GitHub. That catches a corrupted or truncated
download and a tampered mirror. It does not protect against a compromised
release itself; signing releases (for example with cosign or minisign) and
checking the signature here would.
