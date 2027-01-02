package openai

import "github.com/tidwall/gjson"

// startsResponsesOutput is deliberately narrower than the replay/commit guard.
// A terminal event alone cannot establish a first-token time.
func startsResponsesOutput(event string, data []byte) bool {
	switch event {
	case "response.output_text.delta", "response.reasoning_summary_text.delta",
		"response.reasoning_text.delta", "response.function_call_arguments.delta",
		"response.custom_tool_call_input.delta", "response.refusal.delta",
		"response.audio_transcript.delta", "response.audio.delta",
		"response.code_interpreter_call_code.delta", "response.mcp_call_arguments.delta":
		return gjson.GetBytes(data, "delta").Str != ""
	case "response.output_text.done", "response.reasoning_summary_text.done",
		"response.reasoning_text.done", "response.audio_transcript.done":
		return gjson.GetBytes(data, "text").Str != ""
	case "response.refusal.done":
		return gjson.GetBytes(data, "refusal").Str != ""
	case "response.function_call_arguments.done", "response.mcp_call_arguments.done":
		return gjson.GetBytes(data, "arguments").Str != ""
	case "response.custom_tool_call_input.done":
		return gjson.GetBytes(data, "input").Str != ""
	case "response.code_interpreter_call_code.done":
		return gjson.GetBytes(data, "code").Str != ""
	case "response.image_generation_call.partial_image":
		return gjson.GetBytes(data, "partial_image_b64").Str != ""
	case "response.content_part.added", "response.content_part.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		return partHasOutput(gjson.GetBytes(data, "part"))
	case "response.output_item.added", "response.output_item.done":
		item := gjson.GetBytes(data, "item")
		if item.Get("arguments").Str != "" || item.Get("input").Str != "" ||
			item.Get("result").Str != "" || item.Get("code").Str != "" {
			return true
		}
		for _, path := range []string{"content", "summary"} {
			for _, part := range item.Get(path).Array() {
				if partHasOutput(part) {
					return true
				}
			}
		}
	}
	return false
}

func partHasOutput(part gjson.Result) bool {
	return part.Get("text").Str != "" || part.Get("transcript").Str != "" || part.Get("refusal").Str != ""
}
