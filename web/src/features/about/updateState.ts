import { InstallMethod, UpdateState, type UpdateInfo } from '../../api/panmail/v1/system_pb';

/** Whether the server's update service is part way through an install. */
export function updateInProgress(info: UpdateInfo | null | undefined): boolean {
  switch (info?.progress?.state) {
    case UpdateState.REQUESTED:
    case UpdateState.DOWNLOADING:
    case UpdateState.INSTALLING:
    case UpdateState.RESTARTING:
      return true;
    default:
      return false;
  }
}

export function updateStateLabel(state: UpdateState | undefined): string {
  switch (state) {
    case UpdateState.REQUESTED: return 'Waiting for the update service';
    case UpdateState.DOWNLOADING: return 'Downloading and verifying';
    case UpdateState.INSTALLING: return 'Installing';
    case UpdateState.RESTARTING: return 'Restarting Panmail';
    case UpdateState.SUCCEEDED: return 'Updated';
    case UpdateState.FAILED: return 'Update failed';
    case UpdateState.ROLLED_BACK: return 'Rolled back';
    default: return '';
  }
}

export function installMethodLabel(m: InstallMethod | undefined): string {
  switch (m) {
    case InstallMethod.DEB: return 'Debian package (.deb)';
    case InstallMethod.RPM: return 'RPM package (.rpm)';
    case InstallMethod.DOCKER: return 'Container';
    case InstallMethod.KUBERNETES: return 'Kubernetes';
    case InstallMethod.BINARY: return 'Binary';
    default: return 'Unknown';
  }
}

/**
 * Whether the console in this tab is older than the gateway serving it, which
 * is what an update leaves behind until the page is reloaded.
 */
export function consoleIsStale(bundleVersion: string | undefined, serverVersion: string | undefined): boolean {
  // Only between two release numbers. A local build labels its UI with
  // `git describe` and its binary with whatever was passed, and telling a
  // developer to reload over that difference would be noise.
  const release = /^\d+\.\d+\.\d+$/;
  const a = bundleVersion?.trim().replace(/^v/, '');
  const b = serverVersion?.trim().replace(/^v/, '');
  return !!a && !!b && release.test(a) && release.test(b) && a !== b;
}
