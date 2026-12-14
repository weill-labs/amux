package agentsession

import (
	"strconv"
	"strings"
	"time"
)

// linuxClockTicks is USER_HZ, the unit of /proc/<pid>/stat times; Linux
// fixes it at 100 on every architecture amux runs on.
const linuxClockTicks = 100

// parseProcStatStart returns a process's start time from its
// /proc/<pid>/stat line and the boot time (btime) from /proc/stat.
func parseProcStatStart(stat, procStat string) (time.Time, bool) {
	// The command name in parentheses may hold spaces or parentheses, so
	// the fields are counted from its last closing parenthesis. starttime
	// is field 22; the first after ")" is field 3.
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return time.Time{}, false
	}
	fields := strings.Fields(stat[end+1:])
	const startField = 22 - 3
	if len(fields) <= startField {
		return time.Time{}, false
	}
	ticks, err := strconv.ParseInt(fields[startField], 10, 64)
	if err != nil || ticks < 0 {
		return time.Time{}, false
	}
	boot, ok := parseBootTime(procStat)
	if !ok {
		return time.Time{}, false
	}
	return boot.Add(time.Duration(ticks) * time.Second / linuxClockTicks), true
}

func parseBootTime(procStat string) (time.Time, bool) {
	for _, line := range strings.Split(procStat, "\n") {
		value, ok := strings.CutPrefix(line, "btime ")
		if !ok {
			continue
		}
		sec, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || sec <= 0 {
			return time.Time{}, false
		}
		return time.Unix(sec, 0), true
	}
	return time.Time{}, false
}
