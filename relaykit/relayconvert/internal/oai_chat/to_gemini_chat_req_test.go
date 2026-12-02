package oaichat

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	relaymedia "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/media"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenAIChatRequestToGeminiGenerateContentKeepsToolResultImages(t *testing.T) {
	relaymedia.SetMediaResolver(relaymedia.MediaResolver{
		GetBase64Data: func(c context.Context, source types.FileSource, reason ...string) (string, string, error) {
			return "aGVsbG8=", "image/png", nil
		},
	})
	t.Cleanup(func() { relaymedia.SetMediaResolver(relaymedia.MediaResolver{}) })

	assistant := dto.Message{Role: "assistant"}
	assistant.SetToolCalls([]dto.ToolCallRequest{
		{ID: "call_a", Type: "function", Function: dto.FunctionRequest{Name: "screenshot", Arguments: `{}`}},
		{ID: "call_b", Type: "function", Function: dto.FunctionRequest{Name: "lookup", Arguments: `{}`}},
	})

	got, err := OpenAIChatRequestToGeminiGenerateContent(context.Background(), dto.GeneralOpenAIRequest{
		Model: "gemini-test",
		Messages: []dto.Message{
			{Role: "user", Content: "Take a screenshot."},
			assistant,
			{Role: "tool", ToolCallId: "call_a", Content: []any{
				map[string]any{"type": "text", "text": "Here it is."},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,aGVsbG8="}},
			}},
			{Role: "tool", ToolCallId: "call_b", Content: "plain result"},
			{Role: "user", Content: "What color is it?"},
		},
	}, nil)
	require.NoError(t, err)

	require.Len(t, got.Contents, 4)
	toolTurn := got.Contents[2]
	assert.Equal(t, "user", toolTurn.Role)
	require.Len(t, toolTurn.Parts, 3)
	require.NotNil(t, toolTurn.Parts[0].FunctionResponse)
	assert.Equal(t, "screenshot", toolTurn.Parts[0].FunctionResponse.Name)
	assert.Equal(t, map[string]any{"content": "Here it is."}, toolTurn.Parts[0].FunctionResponse.Response)
	require.NotNil(t, toolTurn.Parts[1].FunctionResponse)
	assert.Equal(t, "lookup", toolTurn.Parts[1].FunctionResponse.Name)
	require.NotNil(t, toolTurn.Parts[2].InlineData)
	assert.Equal(t, "image/png", toolTurn.Parts[2].InlineData.MimeType)
	assert.Equal(t, "aGVsbG8=", toolTurn.Parts[2].InlineData.Data)

	assert.Equal(t, "user", got.Contents[3].Role)
	assert.Equal(t, "What color is it?", got.Contents[3].Parts[0].Text)
}
