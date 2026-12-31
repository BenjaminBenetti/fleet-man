package appview

import "fmt"

// Keep the summary and counters above the diagnostic even when a long
// message reaches the node's display limit.
func withMessage(reason, message string) string {
	if message = display(message); message == "" {
		return reason
	}
	if reason == "" {
		return message
	}
	return reason + "\n" + message
}

// Keep the exit code and count together with the container that failed.
// AppNode.Restarts can be the total across several containers or replicas.
func exitReason(prefix string, code int32) string {
	if prefix == "" {
		return fmt.Sprintf("Exited with code %d", code)
	}
	return fmt.Sprintf("%s: exited with code %d", prefix, code)
}

func oomReason(limit string) string {
	if limit == "" {
		return "OOMKilled"
	}
	return "OOMKilled (limit " + limit + ")"
}

func withRestarts(reason string, count uint32) string {
	switch count {
	case 0:
		return reason
	case 1:
		return reason + ", restarted once"
	default:
		return fmt.Sprintf("%s, restarted %d times", reason, count)
	}
}
