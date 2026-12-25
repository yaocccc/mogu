package view

// Questionnaire adds shared question pages to an ordinary select/input form.
// Each occurrence is an immutable snapshot. For multi-question forms,
// Active == len(Questions) is review. Single-question forms submit directly.
type Questionnaire struct {
	Message   string     `json:"message,omitempty"` // optional top-level context shown across all pages
	Questions []Question `json:"questions"`
	Active    int        `json:"active"`
	Problem   string     `json:"problem,omitempty"` // incomplete or invalid review or single-question error
	Submit    string     `json:"submit,omitempty"`  // explicit select value, only on a valid review
}

type Question struct {
	Question           string          `json:"question"`
	Label              string          `json:"label,omitempty"`
	Options            []string        `json:"options,omitempty"`
	OptionDescriptions []string        `json:"optionDescriptions,omitempty"`
	MultiSelect        bool            `json:"multiSelect,omitempty"`
	NoCustom           bool            `json:"noCustom,omitempty"`
	Optional           bool            `json:"optional,omitempty"`
	Answer             *QuestionAnswer `json:"answer,omitempty"` // last saved answer; nil while unanswered
}

// QuestionAnswer keeps arbitrary free text separate from offered choices.
type QuestionAnswer struct {
	Choices []string `json:"choices,omitempty"`
	Custom  []string `json:"custom,omitempty"`
}
