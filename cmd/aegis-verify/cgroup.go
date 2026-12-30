package main

import (
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// DetectCPUs returns the effective CPU count available to the process.
// Priority:
//  1. AEGIS_VERIFY_CPUS env override
//  2. Linux cgroup v2 (/sys/fs/cgroup/cpu.max)
//  3. Linux cgroup v1 (/sys/fs/cgroup/cpu/cpu.cfs_quota_us + cpu.cfs_period_us)
//  4. runtime.NumCPU()
func DetectCPUs() int {
	host := runtime.NumCPU()
	if host < 1 {
		host = 1
	}
	if raw := strings.TrimSpace(os.Getenv("AEGIS_VERIFY_CPUS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			return n
		}
	}
	if data, err := os.ReadFile("/sys/fs/cgroup/cpu.max"); err == nil {
		if n, ok := parseCgroupV2Quota(string(data), host); ok {
			return n
		}
	}
	qBytes, qErr := os.ReadFile("/sys/fs/cgroup/cpu/cpu.cfs_quota_us")
	pBytes, pErr := os.ReadFile("/sys/fs/cgroup/cpu/cpu.cfs_period_us")
	if qErr == nil && pErr == nil {
		if n, ok := parseCgroupV1Quota(string(qBytes), string(pBytes), host); ok {
			return n
		}
	}
	return host
}

func parseCgroupV2Quota(content string, hostCPUs int) (int, bool) {
	fields := strings.Fields(content)
	if len(fields) < 2 || fields[0] == "max" {
		return 0, false
	}
	quota, err1 := strconv.ParseFloat(fields[0], 64)
	period, err2 := strconv.ParseFloat(fields[1], 64)
	if err1 != nil || err2 != nil || quota <= 0 || period <= 0 {
		return 0, false
	}
	return clampCPUs(quota/period, hostCPUs), true
}

func parseCgroupV1Quota(quotaStr, periodStr string, hostCPUs int) (int, bool) {
	quota, err1 := strconv.ParseFloat(strings.TrimSpace(quotaStr), 64)
	period, err2 := strconv.ParseFloat(strings.TrimSpace(periodStr), 64)
	if err1 != nil || err2 != nil || quota <= 0 || period <= 0 {
		return 0, false
	}
	return clampCPUs(quota/period, hostCPUs), true
}

func clampCPUs(ratio float64, hostCPUs int) int {
	n := int(math.Ceil(ratio))
	if n < 1 {
		n = 1
	}
	if hostCPUs > 0 && n > hostCPUs {
		n = hostCPUs
	}
	return n
}
