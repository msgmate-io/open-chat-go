package msgmate

import (
	tooldefs "backend/api/msgmate/tools"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
)

type ToolDefinition = tooldefs.ToolDefinition

// ToolRuntimeContextKey is the private init-map key through which the core
// hands the generation context to an in-process external tool. Tools ignore
// unknown init keys, so this is backward compatible; a tool that wants to
// honour cancellation (eg the native coder's workspace tools, which proxy to
// the integration over HTTP) reads it and threads it into its requests.
const ToolRuntimeContextKey = "_ctx"

// GenericTool is a simplified tool implementation that uses the ToolDefinition
type GenericTool struct {
	BaseTool
	Definition ToolDefinition
}

func (t *GenericTool) RunTool(input interface{}) (string, error) {
	initData, ok := t.ToolInit.(map[string]interface{})
	if !ok || initData == nil {
		initData = map[string]interface{}{}
	}
	return t.Definition.RunFunction(input, initData)
}

// RunToolContext runs the tool with the generation context available to the
// underlying run function via the ToolRuntimeContextKey init entry, so an
// already-dispatched tool body can abort when the user stops the response.
func (t *GenericTool) RunToolContext(ctx context.Context, input interface{}) (string, error) {
	if ctx == nil {
		return t.RunTool(input)
	}
	initData, ok := t.ToolInit.(map[string]interface{})
	if !ok || initData == nil {
		initData = map[string]interface{}{}
	}
	enriched := make(map[string]interface{}, len(initData)+1)
	for key, value := range initData {
		enriched[key] = value
	}
	enriched[ToolRuntimeContextKey] = ctx
	return t.Definition.RunFunction(input, enriched)
}

// ResolveConfirmation delegates to the definition's code-defined resolver when
// present, passing the tool init context. Without a resolver it falls back to
// the static RequiresConfirmation flag, except that a confirmable integration
// tool in an autonomous/trusted chat honours the chat's approval policy instead
// of parking the turn on a confirmation nobody will approve.
func (t *GenericTool) ResolveConfirmation(input interface{}) (bool, string) {
	initData, _ := t.ToolInit.(map[string]interface{})
	// Admin-password step-up is a hard policy gate: neither a code resolver nor
	// the chat's trust/autonomous approval may auto-approve it. The call must
	// pause for the admin's confirmation so the execute endpoint can verify the
	// admin password server-side.
	if t.ConfirmationPolicy != nil && t.ConfirmationPolicy.RequireAdminPassword {
		return true, ""
	}
	if t.Definition.ResolveConfirmation != nil {
		return t.Definition.ResolveConfirmation(input, initData)
	}
	if t.RequiresConfirmation && integrationToolAllowsTrust(initData) {
		return false, ""
	}
	return t.RequiresConfirmation, ""
}

func (t *GenericTool) ParseArguments(input string) (interface{}, error) {
	// Get the type of the input
	inputType := reflect.TypeOf(t.Definition.InputType)

	// Create a new instance based on whether it's a struct or pointer
	var inputTypeValue interface{}
	if inputType.Kind() == reflect.Struct {
		// For struct types, create a new instance directly
		newValue := reflect.New(inputType).Elem()
		inputTypeValue = newValue.Addr().Interface()
	} else if inputType.Kind() == reflect.Ptr {
		// For pointer types, create a new instance of the pointed-to type
		newValue := reflect.New(inputType.Elem())
		inputTypeValue = newValue.Interface()
	} else if inputType.Kind() == reflect.Map {
		newValue := reflect.MakeMap(inputType)
		inputTypeValue = newValue.Interface()
	} else {
		return nil, fmt.Errorf("unsupported input type: %v", inputType.Kind())
	}

	// Unmarshal the JSON into the new instance
	err := json.Unmarshal([]byte(input), &inputTypeValue)
	if err != nil {
		return nil, err
	}

	// If it's a struct type, we need to dereference the pointer
	if inputType.Kind() == reflect.Struct {
		return reflect.ValueOf(inputTypeValue).Elem().Interface(), nil
	}
	if inputType.Kind() == reflect.Map {
		return inputTypeValue, nil
	}

	// For pointer types, return the dereferenced value
	return reflect.ValueOf(inputTypeValue).Elem().Interface(), nil
}

// NewToolFromDefinition creates a new tool from a ToolDefinition
func NewToolFromDefinition(def ToolDefinition) Tool {
	tool := &GenericTool{
		Definition: def,
	}
	tool.BaseTool = BaseTool{
		AdminOnly:                      def.AdminOnly,
		RequiresInit:                   def.RequiresInit,
		RequiresConfirmation:           def.RequiresConfirmation,
		Repeatable:                     def.Repeatable,
		StopOnFirstConfirmableToolCall: def.StopOnFirstConfirmableToolCall,
		ConfirmationBlockMessage:       def.ConfirmationBlockMessage,
		ConfirmationPolicy:             def.ConfirmationPolicy,
		ToolName:                       def.Name,
		ToolFunctionName:               def.FunctionName,
		ToolType:                       "function",
		ToolDescription:                def.Description,
		ToolInput:                      def.InputType,
		ToolInputSchema:                def.InputSchema,
		ToolInitSchema:                 def.InitSchema,
		ToolInit:                       interface{}(nil),
		RequiredParams:                 def.RequiredParams,
		Parameters:                     def.Parameters,
	}
	return tool
}
