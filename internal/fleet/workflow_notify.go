package fleet

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A notify stage tells the user something instead of running an agent: the
// apps that watch the daemon show it as a desktop notification, and the run
// keeps it. It needs no instance and is done as soon as it starts. Its result
// is what it said, so nothing decides on it; it is mostly what a decision's
// case runs.
type WorkflowNotify struct {
	// Message is what it says. {{name}} stands for its input name, and
	// {{name.a.b}} for a field in it (a number indexes an array): a string as
	// it is, anything else as JSON, nothing where there is no such field.
	// Empty, it says that the run reached the stage.
	Message string `json:"message,omitempty" yaml:"message,omitempty"`
}

const (
	// MaxNotifyMessageLen bounds a notify stage's message as written.
	MaxNotifyMessageLen = 1 << 10
	// MaxNotifyTextLen bounds it once its placeholders are filled in: a desktop
	// notification shows a few lines.
	MaxNotifyTextLen = 2 << 10
)

var notifyPlaceholder = regexp.MustCompile(`\{\{\s*([^{}\s.]+)((?:\.[^{}\s.]+)*)\s*\}\}`)

// Placeholders are the input names the message refers to, sorted, once each.
func (n WorkflowNotify) Placeholders() []string {
	var names []string
	for _, m := range notifyPlaceholder.FindAllStringSubmatch(n.Message, -1) {
		names = append(names, m[1])
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// Text is what a visit of the stage says, given its inputs.
func (n WorkflowNotify) Text(workflow, stage string, inputs map[string]json.RawMessage) string {
	msg := strings.TrimSpace(n.Message)
	if msg == "" {
		return fmt.Sprintf("%s reached %s", workflow, stage)
	}
	text := notifyPlaceholder.ReplaceAllStringFunc(msg, func(m string) string {
		sub := notifyPlaceholder.FindStringSubmatch(m)
		value, ok := inputs[sub[1]]
		if !ok {
			return ""
		}
		if sub[2] != "" {
			for _, key := range strings.Split(sub[2][1:], ".") {
				if value, ok = field(value, key); !ok {
					return ""
				}
			}
		}
		return plain(value)
	})
	return clip(text, MaxNotifyTextLen)
}

// field is a key of a JSON object, or an index of an array.
func field(value json.RawMessage, key string) (json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(value, &obj) == nil && obj != nil {
		v, ok := obj[key]
		return v, ok
	}
	var list []json.RawMessage
	i, err := strconv.Atoi(key)
	if err != nil || json.Unmarshal(value, &list) != nil || i < 0 || i >= len(list) {
		return nil, false
	}
	return list[i], true
}

// plain is a JSON value as text: a string as it is, null as nothing.
func plain(value json.RawMessage) string {
	var s string
	if json.Unmarshal(value, &s) == nil {
		return s
	}
	var out bytes.Buffer
	if json.Compact(&out, value) != nil || out.String() == "null" {
		return ""
	}
	return out.String()
}

// clip shortens s to at most n bytes, on a rune boundary, marking the cut.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n-len("…")]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

func validateNotify(id string, st WorkflowStage) error {
	switch {
	case st.Agent != "":
		return fmt.Errorf("stage %s notifies, so it has no agent: remove agent %q, or notify", id, st.Agent)
	case strings.TrimSpace(st.Prompt) != "":
		return fmt.Errorf("stage %s notifies, so it has no instructions: put what it says in its message", id)
	case len(st.ReturnInputs) > 0:
		return fmt.Errorf("stage %s notifies, so it takes no return_inputs", id)
	case st.SwitchOn != "" || len(st.Routes) > 0:
		return fmt.Errorf("stage %s notifies, so its result routes nothing", id)
	case len(st.Notify.Message) > MaxNotifyMessageLen:
		return fmt.Errorf("stage %s: its message is %d bytes, more than %d", id, len(st.Notify.Message), MaxNotifyMessageLen)
	case !utf8.ValidString(st.Notify.Message):
		return fmt.Errorf("stage %s: its message is not text", id)
	}
	for _, name := range st.Notify.Placeholders() {
		if _, ok := st.Inputs[name]; !ok {
			return fmt.Errorf("stage %s: its message names {{%s}}, which is none of its inputs: give it an input %s, or change the name", id, name, name)
		}
	}
	return nil
}
