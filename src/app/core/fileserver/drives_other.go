//go:build !windows && !linux

package fileserver

// DriveInfo descreve um volume lógico / ponto de montagem (stub).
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

func logicalDriveRoots() []string {
	return []string{"/"}
}

func ListDrives() []DriveInfo {
	return []DriveInfo{{Name: "/", Root: "/", Type: "fixed", Ready: true}}
}
