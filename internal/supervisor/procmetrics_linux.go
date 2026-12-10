//go:build linux

// procmetrics_linux.go — 进程级 CPU/内存采集（/proc 文件系统，零依赖）。
package supervisor

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// procCPUMem 从 /proc/{pid}/stat 和 statm 读取进程 CPU 时间与 RSS。
// 返回 (cpuTimeSec, memMB)。进程不存在时返回 (-1, 0)。
func procCPUMem(pid int) (cpuTimeSec, memMB float64) {
	if pid <= 0 {
		return -1, 0
	}
	// /proc/{pid}/stat：utime(field14) + stime(field15)，单位 clock ticks。
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return -1, 0
	}
	s := string(b)
	// comm 可能含空格/括号——在最后一个 ')' 之后分割。
	idx := strings.LastIndexByte(s, ')')
	if idx < 0 {
		return -1, 0
	}
	fields := strings.Fields(s[idx+1:])
	if len(fields) < 13 { // 需要到 field15（idx+13 after ')' offset=0 is field3）
		return -1, 0
	}
	utime, _ := strconv.ParseFloat(fields[11], 64) // field14 → idx11 after ')'
	stime, _ := strconv.ParseFloat(fields[12], 64) // field15 → idx12 after ')'
	const clkTck = 100.0                           // Linux 默认 CLK_TCK
	cpuTimeSec = (utime + stime) / clkTck

	// /proc/{pid}/statm：field2 = RSS pages。
	b2, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	if err == nil {
		f2 := strings.Fields(string(b2))
		if len(f2) >= 2 {
			rssPages, _ := strconv.ParseFloat(f2[1], 64)
			memMB = rssPages * float64(os.Getpagesize()) / (1024 * 1024)
		}
	}
	return cpuTimeSec, memMB
}

var numCPU = 1

func init() {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err == nil {
		numCPU = strings.Count(string(b), "processor")
		if numCPU < 1 {
			numCPU = 1
		}
	}
}
