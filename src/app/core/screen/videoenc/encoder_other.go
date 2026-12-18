//go:build !windows && !darwin

package videoenc

func init() {
	probeHook = func() Capabilities {
		return Capabilities{}
	}
}
