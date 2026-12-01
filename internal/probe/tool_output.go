package probe

import "context"

type toolOutputSinkKey struct{}

type ToolOutputDelta struct {
	CallID      string `json:"id"`
	OperationID string `json:"operation_id"`
	Stream      string `json:"stream"`
	Chunk       string `json:"chunk"`
}

// EmitToolOutput is for the synchronous tool caller. Provider-facing messages
// include only the final tool result, keeping streaming logs out of history.
func EmitToolOutput(ctx context.Context, operationID, stream, chunk string) {
	if sink, ok := ctx.Value(toolOutputSinkKey{}).(func(Event)); ok && chunk != "" {
		output := &ToolOutputDelta{CallID: ToolCallID(ctx), OperationID: operationID, Stream: stream, Chunk: chunk}
		sink(Event{Type: EventToolOutputDelta, ToolOutput: output})
	}
}
