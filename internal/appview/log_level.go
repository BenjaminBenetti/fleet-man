package appview

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// Each stream of each container has its own continuation state. No message
// text survives between lines. In particular, stderr is also where many
// servers send their access logs and startup notices.
type logLevels struct {
	last        string
	postgres    map[uint64]string
	redisReason bool
}

var (
	logTime        = regexp.MustCompile(`^(?:\d{4}[-/]\d\d[-/]\d\d[T ])?\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z|[+-]\d\d:?\d\d)?\s+`)
	klogHeader     = regexp.MustCompile(`^[IWEF]\d{4} \d\d:\d\d:\d\d[. ]`)
	postgresHeader = regexp.MustCompile(`^(?:(?:\S+ )?\[(\d+)\] +(?:\S+@\S+ +)?)?(LOG|INFO|NOTICE|DEBUG[1-5]?|WARNING|ERROR|FATAL|PANIC|HINT|DETAIL|STATEMENT|QUERY|CONTEXT|LOCATION):`)
	redisHeader    = regexp.MustCompile(`^\d+:[A-Z] \d{1,2} \w{3} \d{4} \d\d:\d\d:\d\d\.\d+ ([.#*-]) `)
	erlangFailure  = regexp.MustCompile(`^(?:BOOT FAILED$|Kernel pid terminated \(|Crash dump is being written to:|\{exit,terminating,)`)
	accessStatus   = regexp.MustCompile(`(?:^|["\s])(?:[A-Z]+ +\S+ +HTTP/[\d.]+["']?|(?:GET|HEAD|POST|PUT|DELETE|PATCH|OPTIONS) +/\S*) +([1-5]\d\d)\b`)
	logField       = regexp.MustCompile(`(?i)^(?:\{\s*|(?:[\w.-]+=(?:"(?:[^"\\]|\\.)*"|[^"\s]+)\s+)*?)["']?(?:level|severity|lvl)["']?\s*[:=]\s*["']?(\w+)\b`)
	// A label at the start of the record, after the logger/thread, or
	// between delimiters. A word in arbitrary prose or a URL isn't a label.
	levelHeader    = regexp.MustCompile(`(?i)(?:^|\s\[|\] +| - | \| |^\S+: +)\[?(trace|debug|info|notice|warn(?:ing)?|err(?:or)?|fatal|panic|critical|crit|alert|emerg|severe|failed)(?:[]:|\s]|$)`)
	exceptionStart = regexp.MustCompile(`^(?:Traceback \(most recent call last\)|Exception in thread |Unhandled exception\b|(?:Uncaught |Unhandled )?(?:[\w$]+\.)*[\w$]*(?:Exception|Error)(?: \[[^]]+\])?(?::|$)|http: panic serving |runtime error:|(?:/\S+/)?(?:ba)?sh: (?:line )?\d+: .*: (?:command )?not found$)`)
	stackLine      = regexp.MustCompile(`^(?:goroutine \d+ \[|created by |\S+\.\S+\(.*\)$|panic\(|at \S+\(|Caused by:|Suppressed:|\.\.\. \d+ more|During handling of the above exception|The above exception was the direct cause)`)
)

// LogContinuation identifies lines to put after the primary diagnostic in
// a short preview. Full log searches keep the original order and severity.
func LogContinuation(text string) bool {
	if text == "" || text == hidden || text[0] == ' ' || text[0] == '\t' {
		return true
	}
	line := strings.TrimPrefix(text, logTime.FindString(text))
	if m := postgresHeader.FindStringSubmatch(line); m != nil {
		return namedLevel(m[2]) == ""
	}
	return stackLine.MatchString(line)
}

func (s *logLevels) level(text string) string {
	line := strings.TrimSpace(text)
	if line == "" {
		// Go inserts a blank line between a panic and its goroutines.
		return "info"
	}
	prev := *s
	*s = logLevels{}
	s.last = s.classify(line, text[0] == ' ' || text[0] == '\t', prev)
	if s.last == "" {
		s.last = "info"
	}
	return s.last
}

func (s *logLevels) classify(line string, indented bool, prev logLevels) string {
	if stamp := logTime.FindString(line); stamp != "" {
		line = line[len(stamp):]
		indented = false
	}
	if klogHeader.MatchString(line) {
		switch line[0] {
		case 'I':
			return "info"
		case 'W':
			return "warn"
		default:
			return "error"
		}
	}
	// RabbitMQ can fail before the logger starts. An Erlang crash
	// tuple also begins with a brace.
	if erlangFailure.MatchString(line) {
		return "error"
	}
	if strings.HasPrefix(line, "===") && strings.Trim(line, "=") == "" {
		return prev.last
	}
	if strings.HasPrefix(line, "{") {
		return jsonLogLevel(line)
	}
	// Access loggers (e.g. Uvicorn) can prefix every response with INFO.
	if strings.Contains(line, " /") || strings.Contains(line, "HTTP/") {
		if m := accessStatus.FindStringSubmatch(line); m != nil {
			return statusLevel(m[1])
		}
	}
	// Only access logs need to scan past a long URL. Bound the work for
	// text headers, particularly on long lines with no recognizable level.
	line = line[:min(len(line), 1024)]
	if strings.ContainsAny(line, "=:") {
		if m := logField.FindStringSubmatch(line); m != nil {
			if l := namedLevel(m[1]); l != "" {
				return l
			}
		}
	}
	if m := postgresHeader.FindStringSubmatch(line); m != nil {
		// Backends may write between another connection's ERROR and
		// DETAIL. Keep only a bounded set of recent backend levels.
		var pid uint64
		if m[1] != "" {
			pid, _ = strconv.ParseUint(m[1], 10, 64)
		}
		s.postgres = prev.postgres
		switch m[2] {
		case "DETAIL", "HINT", "STATEMENT", "QUERY", "CONTEXT", "LOCATION":
			if pid == 0 {
				return prev.last
			}
			return s.postgres[pid]
		}
		level := namedLevel(m[2])
		if pid != 0 {
			if s.postgres == nil || len(s.postgres) >= 32 {
				s.postgres = make(map[uint64]string)
			}
			s.postgres[pid] = level
		}
		return level
	}
	if m := redisHeader.FindStringSubmatch(line); m != nil {
		switch m[1] {
		case "#":
			// Redis uses the warning marker even for fatal startup failures.
			if label := levelHeader.FindStringSubmatch(line[len(m[0]):]); label != nil && namedLevel(label[1]) == "error" {
				return "error"
			}
			return "warn"
		case "-", ".":
			return "debug"
		default:
			return "info"
		}
	}
	if strings.HasPrefix(line, "*** FATAL CONFIG FILE ERROR") || prev.redisReason {
		return "error"
	}
	if prev.last == "error" && (strings.HasPrefix(line, "Reading the configuration file,") || strings.HasPrefix(line, ">>> ")) {
		s.redisReason = strings.HasPrefix(line, ">>> ")
		return "error"
	}
	if m := levelHeader.FindStringSubmatch(line); m != nil {
		return namedLevel(m[1])
	}
	if exceptionStart.MatchString(line) {
		return "error"
	}
	if indented || stackLine.MatchString(line) {
		return prev.last
	}
	return "info"
}

func statusLevel(code string) string {
	status, _ := strconv.Atoi(strings.Trim(code, `"`))
	switch status / 100 {
	case 5:
		return "error"
	case 4:
		return "warn"
	case 1, 2, 3:
		return "info"
	}
	return ""
}

func jsonLogLevel(line string) string {
	// Only read the logger's own fields. Both the message and nested
	// exceptions can contain other levels.
	var r struct {
		Level, Severity, Lvl      json.RawMessage
		Request, Status, Req, Res json.RawMessage
	}
	if json.Unmarshal([]byte(line), &r) != nil {
		// A very long record can be cut after its initial level field.
		if m := logField.FindStringSubmatch(line); m != nil {
			return namedLevel(m[1])
		}
		return "info"
	}
	// Common JSON access logs and pino-http's req/res pair.
	if len(r.Request) != 0 {
		if level := statusLevel(string(r.Status)); level != "" {
			return level
		}
	}
	if len(r.Req) != 0 && len(r.Res) != 0 {
		var res struct{ StatusCode json.RawMessage }
		if json.Unmarshal(r.Res, &res) == nil {
			if level := statusLevel(string(res.StatusCode)); level != "" {
				return level
			}
		}
	}
	for _, raw := range []json.RawMessage{r.Level, r.Severity, r.Lvl} {
		if level := namedLevel(strings.Trim(string(raw), `"`)); level != "" {
			return level
		}
	}
	return "info"
}

// The numeric values are the levels used by pino.
func namedLevel(label string) string {
	switch strings.ToLower(label) {
	case "trace", "debug", "debug1", "debug2", "debug3", "debug4", "debug5", "10", "20":
		return "debug"
	case "log", "info", "notice", "30":
		return "info"
	case "warn", "warning", "40":
		return "warn"
	case "err", "error", "fatal", "panic", "critical", "crit", "alert", "emerg", "severe", "failed", "50", "60":
		return "error"
	}
	return ""
}
