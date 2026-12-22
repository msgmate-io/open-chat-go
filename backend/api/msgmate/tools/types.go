package tools

type ToolDefinition struct {
	Name                 string
	FunctionName         string
	Description          string
	AdminOnly            bool
	RequiresInit         bool
	InitSchema           map[string]interface{}
	RequiresConfirmation bool
	// Repeatable marks a tool that must execute every time it is called, even
	// with identical arguments within one turn (observation/input tools such as
	// computer_use_screenshot and computer_use_key). Repeatable tools bypass the
	// per-turn duplicate-call cache.
	Repeatable                     bool
	StopOnFirstConfirmableToolCall bool
	ConfirmationBlockMessage       string
	InputType                      interface{}
	InputSchema                    map[string]interface{}
	RequiredParams                 []string
	Parameters                     map[string]interface{}
	RunFunction                    func(input interface{}, init map[string]interface{}) (string, error)
	// ResolveConfirmation optionally overrides RequiresConfirmation at call
	// time from code (never user config). See
	// toolinterface.ConfirmationResolver.
	ResolveConfirmation func(input interface{}, init map[string]interface{}) (requiresConfirmation bool, resolvedResult string)
	// ConfirmationPolicy is the optional static half of the confirmation
	// contract (ci#1688): the reason shown to the user and whether the approval
	// request gets its own message. Nil keeps the uniform default.
	ConfirmationPolicy *ConfirmationPolicy
}

var RunCallbackExecutor func(initData map[string]interface{}, input map[string]interface{}) error
