package update

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Method is how this copy of Panmail was installed, which decides how it can
// be updated.
type Method int

const (
	MethodUnknown Method = iota
	// MethodDeb and MethodRPM are the goreleaser packages: /usr/bin/panmail,
	// run by systemd. The only methods the console can update on its own.
	MethodDeb
	MethodRPM
	// MethodContainer is a Docker (or Podman) container. The image is
	// immutable; updating means running a newer one.
	MethodContainer
	// MethodKubernetes is a pod. Same as a container, but the operator changes
	// the Deployment rather than the container.
	MethodKubernetes
	// MethodBinary is the tarball, or a binary built from source: whatever
	// runs it is not something Panmail knows how to restart.
	MethodBinary
)

func (m Method) String() string {
	switch m {
	case MethodDeb:
		return "deb"
	case MethodRPM:
		return "rpm"
	case MethodContainer:
		return "docker"
	case MethodKubernetes:
		return "kubernetes"
	case MethodBinary:
		return "binary"
	}
	return "unknown"
}

// ParseMethod reads the --install-method override.
func ParseMethod(s string) (Method, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto":
		return MethodUnknown, nil
	case "deb":
		return MethodDeb, nil
	case "rpm":
		return MethodRPM, nil
	case "docker", "container":
		return MethodContainer, nil
	case "kubernetes", "k8s":
		return MethodKubernetes, nil
	case "binary", "tarball":
		return MethodBinary, nil
	}
	return MethodUnknown, fmt.Errorf("unknown install method %q (want auto, deb, rpm, docker, kubernetes or binary)", s)
}

// PackageFormat is the extension of a package asset.
type PackageFormat string

const (
	FormatDeb PackageFormat = "deb"
	FormatRPM PackageFormat = "rpm"
)

// Format returns the package format for a package method.
func (m Method) Format() (PackageFormat, bool) {
	switch m {
	case MethodDeb:
		return FormatDeb, true
	case MethodRPM:
		return FormatRPM, true
	}
	return "", false
}

// PackagedBinary is where both packages put the executable.
const PackagedBinary = "/usr/bin/panmail"

// Environment is what detection looks at, so tests can describe a machine.
type Environment struct {
	Getenv     func(string) string
	Exists     func(string) bool
	Executable func() (string, error)
	LookPath   func(string) (string, error)
}

// HostEnvironment is the machine this process runs on.
func HostEnvironment() Environment {
	return Environment{
		Getenv: os.Getenv,
		Exists: func(p string) bool {
			_, err := os.Stat(p)
			return err == nil
		},
		Executable: func() (string, error) {
			p, err := os.Executable()
			if err != nil {
				return "", err
			}
			if r, err := filepath.EvalSymlinks(p); err == nil {
				return r, nil
			}
			return p, nil
		},
		LookPath: exec.LookPath,
	}
}

// Detect works out how this copy was installed.
//
// Kubernetes and containers are checked first because a container built from
// the Dockerfile puts the binary at /usr/local/bin, and an image someone built
// from a package could put it at /usr/bin — in neither case may the gateway try
// to install a package inside an image that will be thrown away on restart.
func Detect(env Environment) Method {
	if env.Getenv("KUBERNETES_SERVICE_HOST") != "" {
		return MethodKubernetes
	}
	if env.Exists("/.dockerenv") || env.Exists("/run/.containerenv") {
		return MethodContainer
	}
	exe, err := env.Executable()
	if err == nil && exe == PackagedBinary {
		// dpkg records every file a package owns under /var/lib/dpkg/info;
		// its presence is a cheaper and more reliable test than running
		// dpkg-query, and works without dpkg on the PATH of this process.
		if env.Exists("/var/lib/dpkg/info/panmail.list") {
			return MethodDeb
		}
		if _, err := env.LookPath("rpm"); err == nil {
			return MethodRPM
		}
	}
	return MethodBinary
}

// Arch is the release architecture name for this build.
func Arch() string { return runtime.GOARCH }

// UpgradeCommand is what an operator runs to update by hand, for the methods
// the console cannot update itself (and as the fallback for the ones it can).
func UpgradeCommand(m Method, target Version) string {
	tag := "v" + target.String()
	switch m {
	case MethodDeb, MethodRPM, MethodBinary:
		return "sudo panmail self-update --version " + target.String()
	case MethodContainer:
		return "docker build --build-arg VERSION=" + target.String() +
			" -t panmail:" + target.String() +
			" https://github.com/" + DefaultRepository + ".git#" + tag +
			"  # then recreate the container from panmail:" + target.String()
	case MethodKubernetes:
		return "kubectl set image deployment/panmail panmail=<registry>/panmail:" + target.String()
	}
	return ""
}
