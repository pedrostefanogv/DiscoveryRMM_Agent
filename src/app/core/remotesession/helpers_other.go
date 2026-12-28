//go:build !windows

package remotesession

const frameHeaderLen = 12

func toString(v any) string {
	s, _ := v.(string)
	return s
}

func toInt(v any, defaultVal int) int {
	switch val := v.(type) {
	case float64:
		return int(val)
	case int:
		return val
	case int64:
		return int(val)
	default:
		return defaultVal
	}
}
