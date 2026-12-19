// Package handoff formats disclosure-approved text from a native conversation.
package handoff

import "errors"

const DefaultBudget = 32 << 10

var ErrBudget = errors.New("handoff: insufficient context budget")
var ErrEvidence = errors.New("handoff: invalid evidence")

// PublicText is an explicit disclosure decision, not a synonym for visible in the UI.
type Record struct {
	Role, Text           string
	PublicText, Required bool
}
