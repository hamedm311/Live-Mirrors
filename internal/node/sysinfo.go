package node

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// System describes the server a node runs on.
type System struct {
	Hostname string  `json:"hostname"`
	OS       string  `json:"os"`
	Kernel   string  `json:"kernel"`
	Arch     string  `json:"arch"`
	CPU      string  `json:"cpu"`
	CPUs     int     `json:"cpus"`
	Load1    float64 `json:"load1"`
	MemTotal int64   `json:"mem_total"`
	MemFree  int64   `json:"mem_available"`
	Uptime   int64   `json:"uptime_seconds"`
	Disks    []Disk  `json:"disks"`
}

// Disk is a filesystem that holds mirror files.
type Disk struct {
	Path  string `json:"path"`
	Total int64  `json:"total"`
	Free  int64  `json:"free"`
}

// readSystem reports about this server; dirs are looked up for their
// filesystems (each one is reported once).
func readSystem(dirs []string) System {
	s := System{Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), OS: osName()}
	s.Hostname, _ = os.Hostname()
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		s.Kernel = strings.TrimSpace(string(b))
	}
	s.CPU = procField("/proc/cpuinfo", "model name")
	mem := func(k string) int64 {
		n, _ := strconv.ParseInt(strings.TrimSuffix(procField("/proc/meminfo", k), " kB"), 10, 64)
		return n << 10
	}
	s.MemTotal, s.MemFree = mem("MemTotal"), mem("MemAvailable")
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		s.Load1, _ = strconv.ParseFloat(strings.Fields(string(b) + " 0")[0], 64)
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		up, _ := strconv.ParseFloat(strings.Fields(string(b) + " 0")[0], 64)
		s.Uptime = int64(up)
	}
	seen := map[uint64]bool{}
	for _, d := range dirs {
		var fs syscall.Statfs_t
		var st syscall.Stat_t
		if syscall.Statfs(d, &fs) != nil || syscall.Stat(d, &st) != nil || seen[uint64(st.Dev)] {
			continue
		}
		seen[uint64(st.Dev)] = true
		s.Disks = append(s.Disks, Disk{Path: d, Total: int64(fs.Blocks) * fs.Bsize, Free: int64(fs.Bavail) * fs.Bsize})
	}
	return s
}

func osName() string {
	f, err := os.Open("/etc/os-release")
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "PRETTY_NAME="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

// procField returns the value of the first "name : value" line of a file.
func procField(file, name string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if ok && strings.TrimSpace(k) == name {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
