//go:build linux

package usecases

import (
	"os"
	"syscall"
)

// hostSampler reads the host's CPU time, load average and this process's
// open descriptors straight from procfs, into buffers it owns.
//
// gopsutil, which this replaces on Linux, opens the file, reads it whole into
// a fresh slice and splits it into strings on every call: a few kilobytes and
// dozens of allocations every five seconds for three numbers. The files stay
// open here and are re-read from offset zero, which procfs regenerates, so a
// sample costs three reads and no garbage.
//
// Not safe for concurrent use: the performance tracker is its only caller.
type hostSampler struct {
	stat, loadavg *os.File
	fdDir         int // /proc/self/fd, or -1
	buf           [512]byte
	dirents       [4096]byte

	prevBusy, prevTotal uint64
	primed              bool
}

func newHostSampler() *hostSampler {
	s := &hostSampler{fdDir: -1}
	s.stat, _ = os.Open("/proc/stat")
	s.loadavg, _ = os.Open("/proc/loadavg")
	if fd, err := syscall.Open("/proc/self/fd", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0); err == nil {
		s.fdDir = fd
	}
	return s
}

func (s *hostSampler) close() {
	if s.stat != nil {
		_ = s.stat.Close()
	}
	if s.loadavg != nil {
		_ = s.loadavg.Close()
	}
	if s.fdDir >= 0 {
		_ = syscall.Close(s.fdDir)
		s.fdDir = -1
	}
}

// cpuPercent is the share of CPU time, across every core, spent busy since
// the previous call. The first call has nothing to compare with and reports
// false, as gopsutil's cpu.Percent(0, false) reports 0.
func (s *hostSampler) cpuPercent() (float64, bool) {
	if s.stat == nil {
		return 0, false
	}
	n, err := s.stat.ReadAt(s.buf[:], 0)
	if n == 0 && err != nil {
		return 0, false
	}
	busy, total, ok := parseCPULine(s.buf[:n])
	if !ok {
		return 0, false
	}
	prevBusy, prevTotal, primed := s.prevBusy, s.prevTotal, s.primed
	s.prevBusy, s.prevTotal, s.primed = busy, total, true
	if !primed || total <= prevTotal || busy < prevBusy {
		return 0, false
	}
	pct := float64(busy-prevBusy) / float64(total-prevTotal) * 100
	return min(max(pct, 0), 100), true
}

// load15 is the fifteen-minute load average.
func (s *hostSampler) load15() (float64, bool) {
	if s.loadavg == nil {
		return 0, false
	}
	n, err := s.loadavg.ReadAt(s.buf[:], 0)
	if n == 0 && err != nil {
		return 0, false
	}
	return parseLoad15(s.buf[:n])
}

// openFiles counts this process's open descriptors, not counting the one
// held open on the directory to count them.
func (s *hostSampler) openFiles() (uint32, bool) {
	if s.fdDir < 0 {
		return 0, false
	}
	if _, err := syscall.Seek(s.fdDir, 0, 0); err != nil {
		return 0, false
	}
	var count uint32
	for {
		n, err := syscall.ReadDirent(s.fdDir, s.dirents[:])
		if err != nil {
			return 0, false
		}
		if n <= 0 {
			break
		}
		count += countDirents(s.dirents[:n])
	}
	if count > 0 {
		count-- // the descriptor on /proc/self/fd itself
	}
	return count, true
}

// countDirents counts the linux_dirent64 records in buf, skipping "." and
// "..". The layout: 8 bytes inode, 8 offset, 2 record length, 1 type, then
// the NUL-terminated name.
func countDirents(buf []byte) uint32 {
	var n uint32
	for off := 0; off+19 < len(buf); {
		reclen := int(buf[off+16]) | int(buf[off+17])<<8
		if reclen == 0 || off+reclen > len(buf) {
			break
		}
		name := buf[off+19 : off+reclen]
		if len(name) < 3 || !(name[0] == '.' && (name[1] == 0 || (name[1] == '.' && name[2] == 0))) {
			n++
		}
		off += reclen
	}
	return n
}
