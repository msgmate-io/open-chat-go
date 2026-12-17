package tools

import (
	"encoding/json"
	"strings"
)

// ci#1688: unified tool-calling confirmation contract.
//
// Core tools and integration-provided tools (registered through
// toolinterface.Definition and adapted by
// msgmate.toolDefinitionFromIntegration) describe their confirmation behaviour
// with this single contract, so the chat loop can treat every call uniformly:
//
//   - a confirmable call folds its approval request into the confirmable action
//     payload instead of emitting a second, user-visible confirmation message;
//   - the interruption is never written to the agent transcript, so the agent
//     does not observe a paused tool call as conversation content.
type ConfirmationOutcome string

const (
	// ConfirmationNotRequired means the call can execute immediately.
	ConfirmationNotRequired ConfirmationOutcome = "not_required"
	// ConfirmationAutoApproved means the call is confirmable in principle but the
	// active interaction (autonomous run, trusted session) already approved it,
	// so it executes without pausing.
	ConfirmationAutoApproved ConfirmationOutcome = "auto_approved"
	// ConfirmationRequired means the call pauses until the user approves.
	ConfirmationRequired ConfirmationOutcome = "required"
)

// ConfirmationContract is the single source of truth for a tool call's
// confirmation state.
type ConfirmationContract struct {
	Outcome              ConfirmationOutcome `json:"outcome"`
	Reason               string              `json:"reason,omitempty"`
	ContinueAfterExecute bool                `json:"continue_after_execute,omitempty"`
}

// NewConfirmationContract normalises a resolver result into the contract.
func NewConfirmationContract(required bool, autoApproved bool, reason string, continueAfterExecute bool) ConfirmationContract {
	c := ConfirmationContract{
		Outcome:              ConfirmationNotRequired,
		Reason:               strings.TrimSpace(reason),
		ContinueAfterExecute: continueAfterExecute,
	}
	switch {
	case required:
		c.Outcome = ConfirmationRequired
	case autoApproved:
		c.Outcome = ConfirmationAutoApproved
	}
	return c
}

// BlocksExecution reports whether the call must pause for user approval.
func (c ConfirmationContract) BlocksExecution() bool {
	return c.Outcome == ConfirmationRequired
}

// EmitsSeparateMessage reports whether the core chat loop must send an extra
// confirmation message. It is always false: the approval request travels with
// the confirmable action payload only (ci#1688).
func (c ConfirmationContract) EmitsSeparateMessage() bool { return false }

// Encode renders the contract for embedding in a tool result payload.
func (c ConfirmationContract) Encode() (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ParseConfirmationContract is the inverse of Encode. Empty or malformed
// payloads degrade to ConfirmationNotRequired.
func ParseConfirmationContract(raw string) ConfirmationContract {
	c := ConfirmationContract{Outcome: ConfirmationNotRequired}
	if strings.TrimSpace(raw) == "" {
		return c
	}
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return ConfirmationContract{Outcome: ConfirmationNotRequired}
	}
	switch c.Outcome {
	case ConfirmationRequired, ConfirmationAutoApproved, ConfirmationNotRequired:
	default:
		c.Outcome = ConfirmationNotRequired
	}
	return c
}
