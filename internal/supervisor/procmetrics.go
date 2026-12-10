package supervisor

import (
	"time"
)

// procMetricsPct 由两次采样的 CPU 时间差算出 CPU 占用率，并带回本次采样值。
// 两个平台取 CPU 时间和内存的方式不同（procCPUMem），计算方式相同，所以放在这里。
// 返回的 cpuTimeSec 为 -1 表示这次没有取到有效采样。
func procMetricsPct(pid int, lastCpuTime float64, lastAt time.Time) (cpuPct, cpuTimeSec, memMB float64) {
	cpuTimeSec, memMB = procCPUMem(pid)
	if cpuTimeSec < 0 {
		return 0, -1, 0 // cpuPct=0（可展示）+ cpuTimeSec<0（无有效采样的哨兵）
	}
	if !lastAt.IsZero() {
		if dt := time.Since(lastAt).Seconds(); dt > 0 {
			cpuPct = 100 * (cpuTimeSec - lastCpuTime) / dt
			if cpuPct < 0 {
				cpuPct = 0
			}
			if cpuPct > 100*float64(numCPU) {
				cpuPct = 100 * float64(numCPU) // 多核可超 100%
			}
		}
	}
	return cpuPct, cpuTimeSec, memMB
}
