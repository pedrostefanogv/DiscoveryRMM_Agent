//go:build linux

package fileserver

import (
	"bufio"
	"bytes"
	"os"
	"sort"
	"strings"
	"syscall"
)

// DriveInfo descreve um ponto de montagem visível no host Linux.
type DriveInfo struct {
	Name       string `json:"name"`
	Root       string `json:"root"`
	Label      string `json:"label,omitempty"`
	FileSystem string `json:"fileSystem,omitempty"`
	Type       string `json:"type"`
	TotalBytes int64  `json:"totalBytes,omitempty"`
	FreeBytes  int64  `json:"freeBytes,omitempty"`
	Ready      bool   `json:"ready"`
}

var ignoredMountFSTypes = map[string]bool{
	"proc": true, "sysfs": true, "devtmpfs": true, "devpts": true,
	"tmpfs": true, "cgroup": true, "cgroup2": true, "pstore": true,
	"securityfs": true, "debugfs": true, "tracefs": true, "overlay": true,
	"squashfs": true, "fusectl": true, "configfs": true, "mqueue": true,
	"hugetlbfs": true, "autofs": true, "binfmt_misc": true, "nsfs": true,
}

func logicalDriveRoots() []string {
	drives := ListDrives()
	roots := make([]string, 0, len(drives))
	for _, d := range drives {
		roots = append(roots, d.Root)
	}
	return roots
}

// ListDrives enumera os pontos de montagem reais do Linux via /proc/mounts + Statfs.
func ListDrives() []DriveInfo {
	raw, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return []DriveInfo{{Name: "/", Root: "/", Type: "fixed", Ready: true}}
	}

	seen := map[string]bool{}
	drives := make([]DriveInfo, 0, 8)
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 {
			continue
		}
		dev, mount, fsType := fields[0], fields[1], fields[2]
		if ignoredMountFSTypes[fsType] || seen[mount] {
			continue
		}
		if !strings.HasPrefix(dev, "/dev/") && mount != "/" {
			continue
		}
		var st syscall.Statfs_t
		if err := syscall.Statfs(mount, &st); err != nil {
			continue
		}
		total := int64(st.Blocks) * int64(st.Bsize)
		free := int64(st.Bavail) * int64(st.Bsize)
		if total <= 0 {
			continue
		}
		seen[mount] = true
		drives = append(drives, DriveInfo{
			Name:       mount,
			Root:       mount,
			Label:      dev,
			FileSystem: fsType,
			Type:       "fixed",
			TotalBytes: total,
			FreeBytes:  free,
			Ready:      true,
		})
	}

	if len(drives) == 0 {
		return []DriveInfo{{Name: "/", Root: "/", Type: "fixed", Ready: true}}
	}
	sort.Slice(drives, func(i, j int) bool {
		if drives[i].Root == "/" {
			return true
		}
		if drives[j].Root == "/" {
			return false
		}
		return drives[i].Root < drives[j].Root
	})
	return drives
}
