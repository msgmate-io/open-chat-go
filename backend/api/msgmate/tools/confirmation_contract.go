package tools

import (
	toolinterface "git.msgmate.io/open-chat/open-chat-go-tool-interface/toolinterface"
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
//
// The value type lives in the integration interface module rather than here, so
// an integration can build and read the same contract without importing the
// core; these aliases keep the core spelling (`tooldefs.ConfirmationContract`)
// and make the two literally the same type instead of two lookalike structs.
type ConfirmationOutcome = toolinterface.ConfirmationOutcome

const (
	// ConfirmationNotRequired means the call can execute immediately.
	ConfirmationNotRequired = toolinterface.ConfirmationNotRequired
	// ConfirmationAutoApproved means the call is confirmable in principle but the
	// active interaction (autonomous run, trusted session) already approved it,
	// so it executes without pausing.
	ConfirmationAutoApproved = toolinterface.ConfirmationAutoApproved
	// ConfirmationRequired means the call pauses until the user approves.
	ConfirmationRequired = toolinterface.ConfirmationRequired
)

// ConfirmationContract is the single source of truth for a tool call's
// confirmation state.
type ConfirmationContract = toolinterface.ConfirmationContract

// ConfirmationPolicy is the optional, static half of the contract an
// integration (or a core tool) can declare. A nil policy keeps the uniform
// default: a derived reason and no separate confirmation message.
type ConfirmationPolicy = toolinterface.ConfirmationPolicy

// NewConfirmationContract normalises a resolver result into the contract.
func NewConfirmationContract(required bool, autoApproved bool, reason string, continueAfterExecute bool) ConfirmationContract {
	return toolinterface.NewConfirmationContract(required, autoApproved, reason, continueAfterExecute)
}

// ParseConfirmationContract is the inverse of Encode. Empty or malformed
// payloads degrade to ConfirmationNotRequired.
func ParseConfirmationContract(raw string) ConfirmationContract {
	return toolinterface.ParseConfirmationContract(raw)
}
