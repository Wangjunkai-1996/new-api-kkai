package common

import (
	"strings"

	"github.com/MoeForge/moego/ojson"
)

// Record irreversible output before any attempted downstream write.
type ResponsesBoundary struct{ Risk string }

func (b *ResponsesBoundary) Observe(kind, data string) {
	if b.Risk == "tool" {
		return
	}
	switch kind {
	case "response.created", "response.in_progress":
		v := ojson.Parse(data)
		if v.Get("response.output.0").Exists() || v.Get("response.tool_calls").Exists() || v.Get("response.function_call").Exists() || v.Get("item").Exists() {
			b.Risk = "tool"

		}
	case "response.web_search_call.in_progress", "response.mcp_call.in_progress", "response.code_interpreter_call.in_progress":
		b.Risk = "tool"
	case "response.output_item.added", "response.output_item.done":
		item := ojson.Get(data, "item.type").Str
		switch {
		case strings.HasSuffix(item, "_call"):
			b.Risk = "tool"
		case item == "message" && kind == "response.output_item.done":
			b.Risk = "message"
		case item == "reasoning" && b.Risk == "":
			b.Risk = "reasoning"
		}
	case "response.function_call_arguments.delta", "response.function_call_arguments.done", "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done":
		b.Risk = "tool"
	}
}
