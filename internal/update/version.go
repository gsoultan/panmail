// Package update finds out whether a newer Panmail release exists and, where
// the installation allows it, installs one.
//
// Two processes take part, and the split is the point of the design. The
// gateway runs as the unprivileged panmail user and cannot replace
// /usr/bin/panmail, which root owns — nor should it be able to: a process that
// can rewrite its own binary turns any remote code execution into a permanent
// one. So the gateway only checks GitHub and, when a super admin asks, writes a
// one-line request naming a version. A root-owned systemd unit
// (panmail-update.service, started by panmail-update.path when the request
// appears) reads that version, decides for itself whether it is a legitimate
// upgrade, downloads the package from the GitHub release, checks it against
// the release's checksums.txt, installs it, restarts the gateway and rolls
// back if the new one does not stay up.
//
// The request is deliberately the only thing that crosses from the gateway to
// root, and it carries nothing the helper trusts: a version string that must
// parse, must be newer than what is installed, and must be a published,
// non-prerelease GitHub release. A compromised gateway can therefore at worst
// ask for an upgrade to a genuine newer release.
package update

import (
	"fmt"
	"strconv"
	"strings"
)

// Version is a parsed release number: MAJOR.MINOR.PATCH with an optional
// pre-release suffix. Build metadata and the `git describe` tail
// ("-3-gabc1234") are kept in Pre so that a build past a tag still compares as
// that tag's line rather than failing to parse.
type Version struct {
	Major, Minor, Patch int
	Pre                 string
}

// ParseVersion reads "2.2.6", "v2.2.6", "2.2.6-rc.1" or "2.2.6-3-gabc1234".
// Anything else, such as "development", is an error: there is nothing to
// compare it to.
func ParseVersion(s string) (Version, error) {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "v"))
	if s == "" {
		return Version{}, fmt.Errorf("empty version")
	}
	core, pre, _ := strings.Cut(s, "-")
	core, _, _ = strings.Cut(core, "+")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return Version{}, fmt.Errorf("version %q is not MAJOR.MINOR.PATCH", s)
	}
	var n [3]int
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || (len(p) > 1 && p[0] == '0') {
			return Version{}, fmt.Errorf("version %q has a bad number %q", s, p)
		}
		n[i] = v
	}
	return Version{Major: n[0], Minor: n[1], Patch: n[2], Pre: pre}, nil
}

// String renders the version without a leading "v", matching main.Version.
func (v Version) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

// Compare returns -1, 0 or 1. A pre-release sorts before its release, as in
// semver; two different suffixes on the same core compare as equal, because
// neither a describe tail nor an rc number is something this package installs.
func (v Version) Compare(o Version) int {
	for _, d := range [3][2]int{{v.Major, o.Major}, {v.Minor, o.Minor}, {v.Patch, o.Patch}} {
		if d[0] != d[1] {
			if d[0] < d[1] {
				return -1
			}
			return 1
		}
	}
	switch {
	case v.Pre == "" && o.Pre != "":
		return 1
	case v.Pre != "" && o.Pre == "":
		return -1
	}
	return 0
}

// IsDescribeBuild reports whether the suffix is a `git describe` tail, meaning
// the build is a commit past the tag rather than a pre-release before it.
func (v Version) IsDescribeBuild() bool {
	if v.Pre == "" {
		return false
	}
	parts := strings.Split(v.Pre, "-")
	if len(parts) < 2 {
		return false
	}
	if _, err := strconv.Atoi(parts[0]); err != nil {
		return false
	}
	return strings.HasPrefix(parts[1], "g")
}

// Newer reports whether latest is a newer release than current. A build that
// is commits past a tag counts as at least that tag, so a developer running
// 2.2.6-3-gabc is not told 2.2.6 is an update.
func Newer(current, latest Version) bool {
	if current.IsDescribeBuild() {
		current.Pre = ""
	}
	return latest.Compare(current) > 0
}
