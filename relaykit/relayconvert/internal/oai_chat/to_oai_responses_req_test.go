package oaichat

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChatCompletionsRequestToResponsesRequestInstructionsAndTools(t *testing.T) {
	req := &dto.GeneralOpenAIRequest{
		Model: "gpt-test",
		N:     lo.ToPtr(1),
		Messages: []dto.Message{
			{Role: "system", Content: "system rules"},
			{Role: "developer", Content: "developer rules"},
			{Role: "user", Content: []any{
				map[string]any{"type": "text", "text": "look"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.test/a.png"}},
			}},
			assistantMessageWithTool("partial text", "call_1", "lookup", `{"q":"x"}`),
			{Role: "tool", ToolCallId: "call_1", Content: "tool result"},
		},
	}

	got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), req)
	require.NoError(t, err)

	assert.Equal(t, "gpt-test", got.Model)
	assert.Equal(t, `"system rules\n\ndeveloper rules"`, string(got.Instructions))
	assert.Equal(t, "input_image", gjson.GetBytes(got.Input, "0.content.1.type").String())
	assert.Equal(t, "function_call", gjson.GetBytes(got.Input, "2.type").String())
	assert.Equal(t, "call_1", gjson.GetBytes(got.Input, "2.call_id").String())
	assert.Equal(t, "function_call_output", gjson.GetBytes(got.Input, "3.type").String())
}

func TestChatCompletionsRequestToResponsesRequestJSONObjectSystemPrompt(t *testing.T) {
	jsonObject := &dto.ResponseFormat{Type: "json_object"}
	user := dto.Message{Role: "user", Content: "is it an animal?"}

	tests := []struct {
		name             string
		format           *dto.ResponseFormat
		messages         []dto.Message
		wantInstructions string
		wantDeveloper    string
		wantInputItems   int64
	}{
		{
			name:           "system prompt is the only mention",
			format:         jsonObject,
			messages:       []dto.Message{{Role: "system", Content: "Return json."}, user},
			wantDeveloper:  "Return json.",
			wantInputItems: 2,
		},
		{
			name:           "mention is case-insensitive and prompts stay joined",
			format:         jsonObject,
			messages:       []dto.Message{{Role: "system", Content: "Be brief."}, {Role: "developer", Content: "Return JSON."}, user},
			wantDeveloper:  "Be brief.\n\nReturn JSON.",
			wantInputItems: 2,
		},
		{
			name:   "tool arguments and outputs do not count as a mention",
			format: jsonObject,
			messages: []dto.Message{
				{Role: "system", Content: "Return json."},
				user,
				assistantMessageWithTool("", "call_1", "lookup", `{"q":"json"}`),
				{Role: "tool", ToolCallId: "call_1", Content: "json"},
			},
			wantDeveloper:  "Return json.",
			wantInputItems: 5,
		},
		{
			name:             "user string already mentions it",
			format:           jsonObject,
			messages:         []dto.Message{{Role: "system", Content: "Return json."}, {Role: "user", Content: "Answer in JSON"}},
			wantInstructions: "Return json.",
			wantInputItems:   1,
		},
		{
			name:   "user content part already mentions it",
			format: jsonObject,
			messages: []dto.Message{{Role: "system", Content: "Return json."}, {Role: "user", Content: []any{
				map[string]any{"type": "text", "text": "Answer in json"},
			}}},
			wantInstructions: "Return json.",
			wantInputItems:   1,
		},
		{
			name:             "nobody mentions it, upstream still rejects",
			format:           jsonObject,
			messages:         []dto.Message{{Role: "system", Content: "Return an object."}, user},
			wantInstructions: "Return an object.",
			wantInputItems:   1,
		},
		{
			name:             "json_schema is untouched",
			format:           &dto.ResponseFormat{Type: "json_schema", JsonSchema: json.RawMessage(`{"name":"a","schema":{"type":"object"}}`)},
			messages:         []dto.Message{{Role: "system", Content: "Return json."}, user},
			wantInstructions: "Return json.",
			wantInputItems:   1,
		},
		{
			name:             "no response format is untouched",
			messages:         []dto.Message{{Role: "system", Content: "Return json."}, user},
			wantInstructions: "Return json.",
			wantInputItems:   1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
				Model:          "gpt-test",
				ResponseFormat: tt.format,
				Messages:       tt.messages,
			})
			require.NoError(t, err)

			assert.Equal(t, tt.wantInputItems, gjson.GetBytes(got.Input, "#").Int())
			if tt.wantDeveloper != "" {
				assert.Empty(t, got.Instructions)
				assert.Equal(t, "developer", gjson.GetBytes(got.Input, "0.role").String())
				assert.Equal(t, tt.wantDeveloper, gjson.GetBytes(got.Input, "0.content").String())
				return
			}
			assert.Equal(t, tt.wantInstructions, gjson.ParseBytes(got.Instructions).String())
			assert.Equal(t, "user", gjson.GetBytes(got.Input, "0.role").String())
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestImageDetail(t *testing.T) {
	tests := []struct {
		name     string
		imageURL any
		want     string
	}{
		{name: "object without detail defaults to auto", imageURL: map[string]any{"url": "https://example.test/a.png"}, want: "auto"},
		{name: "low detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "low"}, want: "low"},
		{name: "high detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "high"}, want: "high"},
		{name: "auto detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "auto"}, want: "auto"},
		{name: "original detail is preserved", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "original"}, want: "original"},
		{name: "unknown detail falls back to auto", imageURL: map[string]any{"url": "https://example.test/a.png", "detail": "bogus"}, want: "auto"},
		{name: "plain string url defaults to auto", imageURL: "https://example.test/a.png", want: "auto"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
				Model: "gpt-test",
				Messages: []dto.Message{{Role: "user", Content: []any{
					map[string]any{"type": "image_url", "image_url": tt.imageURL},
				}}},
			})
			require.NoError(t, err)

			assert.Equal(t, "input_image", gjson.GetBytes(got.Input, "0.content.0.type").String())
			assert.Equal(t, tt.want, gjson.GetBytes(got.Input, "0.content.0.detail").String())
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestPreservesPromptCacheKey(t *testing.T) {
	t.Run("present", func(t *testing.T) {
		key := "session-\"quoted\"\\path\n世界"
		got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
			Model:          "gpt-test",
			Messages:       []dto.Message{{Role: "user", Content: "hello"}},
			PromptCacheKey: key,
		})
		require.NoError(t, err)

		keyRaw, err := kitutil.Marshal(key)
		require.NoError(t, err)
		assert.Equal(t, keyRaw, []byte(got.PromptCacheKey))

		encoded, err := kitutil.Marshal(got)
		require.NoError(t, err)
		assert.Equal(t, key, gjson.GetBytes(encoded, "prompt_cache_key").String())
	})

	t.Run("absent", func(t *testing.T) {
		got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
			Model:    "gpt-test",
			Messages: []dto.Message{{Role: "user", Content: "hello"}},
		})
		require.NoError(t, err)

		encoded, err := kitutil.Marshal(got)
		require.NoError(t, err)
		assert.False(t, gjson.GetBytes(encoded, "prompt_cache_key").Exists())
	})
}

func TestChatCompletionsRequestToResponsesRequestPreservesQwenThinkingBudget(t *testing.T) {
	tests := []struct {
		name   string
		budget json.RawMessage
		want   int64
	}{
		{name: "positive budget", budget: json.RawMessage(`128`), want: 128},
		{name: "zero budget", budget: json.RawMessage(`0`), want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &dto.GeneralOpenAIRequest{
				Model:          "qwen-plus",
				EnableThinking: json.RawMessage(`true`),
				ThinkingBudget: tt.budget,
				Messages: []dto.Message{
					{Role: "user", Content: "hello"},
				},
			}

			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), req)
			require.NoError(t, err)
			assert.Equal(t, tt.budget, got.ThinkingBudget)

			encoded, err := kitutil.Marshal(got)
			require.NoError(t, err)

			assert.True(t, gjson.GetBytes(encoded, "enable_thinking").Bool())
			value := gjson.GetBytes(encoded, "thinking_budget")
			assert.True(t, value.Exists())
			assert.Equal(t, tt.want, value.Int())
		})
	}
}

func TestChatCompletionsRequestToResponsesRequestRejectsMultipleChoices(t *testing.T) {
	_, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
		Model: "gpt-test",
		N:     lo.ToPtr(2),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "n>1")
}

func TestChatCompletionsRequestToResponsesRequestPreservesPenalties(t *testing.T) {
	tests := []struct {
		name          string
		frequency     *float64
		frequencyWant json.RawMessage
		presence      *float64
		presenceWant  json.RawMessage
	}{
		{
			name:          "positive values",
			frequency:     lo.ToPtr(0.5),
			frequencyWant: json.RawMessage(`0.5`),
			presence:      lo.ToPtr(1.5),
			presenceWant:  json.RawMessage(`1.5`),
		},
		{
			name:          "explicit zero values",
			frequency:     lo.ToPtr(0.0),
			frequencyWant: json.RawMessage(`0`),
			presence:      lo.ToPtr(0.0),
			presenceWant:  json.RawMessage(`0`),
		},
		{
			name:      "unset stays nil",
			frequency: nil,
			presence:  nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
				Model:            "gpt-test",
				Messages:         []dto.Message{{Role: "user", Content: "hello"}},
				FrequencyPenalty: tt.frequency,
				PresencePenalty:  tt.presence,
			})
			require.NoError(t, err)

			assert.Equal(t, tt.frequencyWant, got.FrequencyPenalty)
			assert.Equal(t, tt.presenceWant, got.PresencePenalty)
		})
	}
}

func assistantMessageWithTool(content string, id string, name string, args string) dto.Message {
	msg := dto.Message{Role: "assistant", Content: content}
	msg.SetToolCalls([]dto.ToolCallRequest{
		{
			ID:   id,
			Type: "function",
			Function: dto.FunctionRequest{
				Name:      name,
				Arguments: args,
			},
		},
	})
	return msg
}

func TestChatCompletionsRequestToResponsesRequestToolResultMedia(t *testing.T) {
	assistant := dto.Message{Role: "assistant"}
	assistant.SetToolCalls([]dto.ToolCallRequest{{ID: "call_1", Type: "function", Function: dto.FunctionRequest{Name: "screenshot", Arguments: `{}`}}})

	convert := func(t *testing.T, content any) []byte {
		t.Helper()
		got, err := ChatCompletionsRequestToResponsesRequest(context.Background(), &dto.GeneralOpenAIRequest{
			Model: "gpt-test",
			Messages: []dto.Message{
				{Role: "user", Content: "Take a screenshot."},
				assistant,
				{Role: "tool", ToolCallId: "call_1", Content: content},
			},
		})
		require.NoError(t, err)
		return got.Input
	}

	t.Run("image becomes input_image", func(t *testing.T) {
		input := convert(t, []any{
			map[string]any{"type": "text", "text": "Here it is."},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,aGVsbG8=", "detail": "high"}},
		})
		output := gjson.GetBytes(input, `#(type=="function_call_output").output`)
		require.True(t, output.IsArray(), output.Raw)
		assert.Equal(t, "input_text", output.Get("0.type").String())
		assert.Equal(t, "Here it is.", output.Get("0.text").String())
		assert.Equal(t, "input_image", output.Get("1.type").String())
		assert.Equal(t, "data:image/png;base64,aGVsbG8=", output.Get("1.image_url").String())
		assert.Equal(t, "high", output.Get("1.detail").String())
	})

	t.Run("string result stays a string", func(t *testing.T) {
		output := gjson.GetBytes(convert(t, "plain"), `#(type=="function_call_output").output`)
		assert.Equal(t, gjson.String, output.Type)
		assert.Equal(t, "plain", output.String())
	})

	t.Run("text-only parts keep the legacy string", func(t *testing.T) {
		output := gjson.GetBytes(convert(t, []any{map[string]any{"type": "text", "text": "only text"}}), `#(type=="function_call_output").output`)
		assert.Equal(t, gjson.String, output.Type)
		assert.Contains(t, output.String(), "only text")
	})
}
