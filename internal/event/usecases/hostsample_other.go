//go:build !linux

package usecases

import (
	"os"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/load"
)

// hostSampler is gopsutil everywhere but Linux, where procfs is read
// directly; see hostsample_linux.go.
type hostSampler struct{}

func newHostSampler() *hostSampler { return &hostSampler{} }

func (*hostSampler) close() {}

func (*hostSampler) cpuPercent() (float64, bool) {
	p, err := cpu.Percent(0, false)
	if err != nil || len(p) == 0 {
		return 0, false
	}
	return p[0], true
}

func (*hostSampler) load15() (float64, bool) {
	l, err := load.Avg()
	if err != nil {
		return 0, false
	}
	return l.Load15, true
}

func (*hostSampler) openFiles() (uint32, bool) {
	if entries, err := os.ReadDir("/dev/fd"); err == nil {
		return uint32(len(entries)), true
	}
	return 0, false
}
