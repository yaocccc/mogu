package view

// Questionnaire adds shared question pages to an ordinary select/input form.
// Each occurrence is an immutable snapshot. Active == len(Questions) is review.
type Questionnaire struct {
	Questions []Question `json:"questions"`
	Active    int        `json:"active"`
	Problem   string     `json:"problem,omitempty"` // incomplete or invalid review
	Submit    string     `json:"submit,omitempty"`  // explicit select value, only on a valid review
}

type Question struct {
	Question    string          `json:"question"`
	Label       string          `json:"label,omitempty"`
	Options     []string        `json:"options,omitempty"`
	MultiSelect bool            `json:"multiSelect,omitempty"`
	Answer      *QuestionAnswer `json:"answer,omitempty"` // last saved answer; nil while unanswered
}

// QuestionAnswer keeps arbitrary free text separate from offered choices.
type QuestionAnswer struct {
	Choices []string `json:"choices,omitempty"`
	Custom  []string `json:"custom,omitempty"`
}
