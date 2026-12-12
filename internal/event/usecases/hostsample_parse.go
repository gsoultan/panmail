package usecases

// parseCPULine reads the aggregate "cpu" line at the start of /proc/stat and
// returns busy and total jiffies, as gopsutil counts them: total is user,
// nice, system, idle, iowait, irq, softirq and steal (guest time is already
// inside user and nice), and idle and iowait are the time not busy.
func parseCPULine(b []byte) (busy, total uint64, ok bool) {
	if len(b) < 4 || b[0] != 'c' || b[1] != 'p' || b[2] != 'u' || b[3] != ' ' {
		return 0, 0, false
	}
	var fields [8]uint64
	i, f := 4, 0
	for f < len(fields) {
		for i < len(b) && b[i] == ' ' {
			i++
		}
		if i >= len(b) || b[i] < '0' || b[i] > '9' {
			break
		}
		var v uint64
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			v = v*10 + uint64(b[i]-'0')
			i++
		}
		fields[f] = v
		f++
	}
	if f < 4 {
		return 0, 0, false
	}
	for _, v := range fields[:f] {
		total += v
	}
	idle := fields[3] + fields[4]
	return total - idle, total, true
}

// parseLoad15 reads the third figure of /proc/loadavg, "0.42 0.31 0.27 ...".
func parseLoad15(b []byte) (float64, bool) {
	i := 0
	for field := 0; field < 2; field++ {
		for i < len(b) && b[i] != ' ' {
			i++
		}
		for i < len(b) && b[i] == ' ' {
			i++
		}
	}
	if i >= len(b) {
		return 0, false
	}
	var whole, frac, scale float64 = 0, 0, 1
	seen := false
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		whole = whole*10 + float64(b[i]-'0')
		i++
		seen = true
	}
	if i < len(b) && b[i] == '.' {
		i++
		for i < len(b) && b[i] >= '0' && b[i] <= '9' {
			frac = frac*10 + float64(b[i]-'0')
			scale *= 10
			i++
			seen = true
		}
	}
	return whole + frac/scale, seen
}
