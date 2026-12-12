package driver

import (
	"encoding/json"
	"strings"
)

// Questions is the existing single-choice/free-text questionnaire contract
// shared by the two clients. Answers keep the original question order.
type Question struct {
	Text    string   `json:"question"`
	Options []string `json:"options,omitempty"`
}
type Questions []Question

const QuestionnaireTitle = "pi-goui:ask-question:v1"

func (q Questions) Payload() string {
	raw, _ := json.Marshal(struct {
		Questions Questions `json:"questions"`
	}{q})
	return string(raw)
}

func (q Questions) Answers(value string) ([]string, bool) {
	var v struct {
		Cancelled bool
		Answers   []struct {
			Completed bool
			Answers   []string
		}
	}
	if len(q) == 0 || len(value) > 64<<10 || json.Unmarshal([]byte(value), &v) != nil || v.Cancelled || len(v.Answers) != len(q) {
		return nil, false
	}
	out := make([]string, len(q))
	for i, a := range v.Answers {
		if !a.Completed || len(a.Answers) != 1 || strings.TrimSpace(a.Answers[0]) == "" || len(a.Answers[0]) > 8192 {
			return nil, false
		}
		out[i] = a.Answers[0]
	}
	return out, true
}
