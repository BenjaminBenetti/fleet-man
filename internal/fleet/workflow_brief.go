package fleet

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// StageBrief is what each visit of a stage is told besides where its inputs
// are: the stage's own instructions and, when its result decides, the cases
// it may choose and what each one does. The trigger's prompt and the agent's
// system prompt are not part of it.
type StageBrief struct {
	Instructions string         `json:"instructions,omitempty"`
	Decision     *DecisionBrief `json:"decision,omitempty"`
}

// DecisionBrief is the contract of the decision on a stage's result.
type DecisionBrief struct {
	// ID is the decision's; empty for a stage's own switch_on routes.
	ID string `json:"id,omitempty"`
	// Field is the path in the result, without "output.".
	Field string      `json:"field"`
	Cases []CaseBrief `json:"cases"`
}

// CaseBrief is one value the deciding agent may choose.
type CaseBrief struct {
	Value      string `json:"value"`
	Meaning    string `json:"meaning,omitempty"`
	Then       string `json:"then"`
	To         string `json:"to,omitempty"`
	Finish     string `json:"finish,omitempty"`
	ReturnTo   string `json:"return_to,omitempty"`
	MaxReturns int32  `json:"max_returns,omitempty"`
	OnLimit    string `json:"on_limit,omitempty"`
}

// Brief is the brief of a stage of w.
func (w Workflow) Brief(stage string) StageBrief {
	st := w.Stages[stage]
	b := StageBrief{Instructions: strings.TrimSpace(st.Prompt)}
	if id, d, ok := w.DecisionAfter(stage); ok {
		db := &DecisionBrief{ID: id, Field: d.Field}
		for _, value := range slices.Sorted(maps.Keys(d.Cases)) {
			c := d.Cases[value]
			db.Cases = append(db.Cases, caseBrief(stage, value, strings.TrimSpace(c.Meaning), WorkflowRoute{Finish: c.Finish, ReturnTo: c.ReturnTo, MaxReturns: c.MaxReturns, OnLimit: c.OnLimit}, c.To))
		}
		b.Decision = db
	} else if st.SwitchOn != "" {
		db := &DecisionBrief{Field: strings.TrimPrefix(st.SwitchOn, "output.")}
		for _, value := range slices.Sorted(maps.Keys(st.Routes)) {
			db.Cases = append(db.Cases, caseBrief(stage, value, "", st.Routes[value], ""))
		}
		b.Decision = db
	}
	return b
}

func caseBrief(stage, value, meaning string, r WorkflowRoute, to string) CaseBrief {
	c := CaseBrief{Value: value, Meaning: meaning, To: to, Finish: r.Finish, ReturnTo: r.ReturnTo, MaxReturns: int32(r.MaxReturns), OnLimit: r.OnLimit}
	switch {
	case to != "":
		c.Then = fmt.Sprintf("Fleet runs stage %s next.", to)
	case r.Finish != "":
		c.Then = fmt.Sprintf("the run ends as %s.", outcomeText(r.Finish))
	case r.ReturnTo == stage:
		c.Then = fmt.Sprintf("Fleet runs this stage again, at most %d times in this run; after that the run ends as %s.", r.MaxReturns, outcomeText(r.OnLimit))
	default:
		c.Then = fmt.Sprintf("Fleet sends the run back to stage %s for another round, at most %d times in this run; after that the run ends as %s.", r.ReturnTo, r.MaxReturns, outcomeText(r.OnLimit))
	}
	return c
}

func outcomeText(o string) string { return strings.ReplaceAll(o, "_", " ") }

// Text is the brief as the part of a visit's prompt that follows the line
// about its inputs and output; empty when there is nothing to say.
func (b StageBrief) Text() string {
	var parts []string
	if b.Instructions != "" {
		parts = append(parts, "Instructions for this stage:\n"+b.Instructions)
	}
	if d := b.Decision; d != nil && len(d.Cases) > 0 {
		var s strings.Builder
		fmt.Fprintf(&s, "Your result decides what happens next. Set the string field %q of your JSON object to exactly one of these values:", d.Field)
		for _, c := range d.Cases {
			fmt.Fprintf(&s, "\n- %q", c.Value)
			if c.Meaning != "" {
				fmt.Fprintf(&s, ": %s", strings.ReplaceAll(c.Meaning, "\n", "\n  "))
			}
			fmt.Fprintf(&s, "\n  If you choose it, %s", c.Then)
		}
		example, _ := json.Marshal(nest(strings.Split(d.Field, "."), d.Cases[0].Value))
		fmt.Fprintf(&s, "\nChoose the one value whose meaning fits. Only what that value leads to happens: the stages of the other values do not run. A missing field or any other value fails the run. For example, your result may contain %s.", example)
		parts = append(parts, s.String())
	}
	return strings.Join(parts, "\n\n")
}

func nest(path []string, value string) map[string]any {
	if len(path) == 1 {
		return map[string]any{path[0]: value}
	}
	return map[string]any{path[0]: nest(path[1:], value)}
}

// DecisionValue reads a decision's field of a published result: the value of
// a string field, or why there is none.
func DecisionValue(result []byte, field string) (string, error) {
	value := json.RawMessage(result)
	for _, key := range strings.Split(field, ".") {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(value, &obj); err != nil || obj == nil {
			return "", fmt.Errorf("the result has no field %q", field)
		}
		v, ok := obj[key]
		if !ok {
			return "", fmt.Errorf("the result has no field %q", field)
		}
		value = v
	}
	var s string
	// null would decode to "" without an error.
	if err := json.Unmarshal(value, &s); err != nil || !bytes.HasPrefix(bytes.TrimSpace(value), []byte(`"`)) {
		shown := string(value)
		if len(shown) > 80 {
			shown = shown[:80] + "…"
		}
		return "", fmt.Errorf("field %q is %s, not a string", field, shown)
	}
	return s, nil
}
