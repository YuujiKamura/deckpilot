package cmd

import (
	"time"

	"golang.org/x/sys/windows"
)

type auditCPUPoint struct {
	at, created time.Time
	ticks       int64
}

func auditProcessStartedNear(pid uint32, launch time.Time) bool {
	if pid == 0 || launch.IsZero() {
		return false
	}
	point, err := readAuditCPUPoint(pid)
	if err != nil {
		return false
	}
	delta := point.created.Sub(launch)
	return delta >= -3*time.Second && delta <= auditLaunchWindow
}

func readAuditCPUPoint(pid uint32) (auditCPUPoint, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return auditCPUPoint{}, err
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return auditCPUPoint{}, err
	}
	ticks := func(t windows.Filetime) int64 {
		return int64(t.HighDateTime)<<32 | int64(t.LowDateTime)
	}
	return auditCPUPoint{
		at: time.Now(), created: time.Unix(0, created.Nanoseconds()), ticks: ticks(kernel) + ticks(user),
	}, nil
}

func (a *idleAuditor) sampleCPU(pid uint32, next map[uint32]auditCPUPoint) *float64 {
	point, err := readAuditCPUPoint(pid)
	if err != nil {
		return nil
	}
	next[pid] = point
	last := a.cpu[pid]
	if last.at.IsZero() || !last.created.Equal(point.created) || point.ticks < last.ticks {
		return nil
	}
	percent := float64(point.ticks-last.ticks) / float64(point.at.Sub(last.at))
	percent *= 10000 // CPU time is in 100 ns ticks, wall time in ns.
	return &percent
}
