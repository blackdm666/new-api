package dto

import (
	"testing"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiChatResponseUsageMetadataPresence(t *testing.T) {
	var missing GeminiChatResponse
	require.NoError(t, kitutil.Unmarshal([]byte(`{"candidates":[]}`), &missing))
	assert.False(t, missing.HasUsageMetadata)
	assert.Nil(t, missing.GetUsageMetadata())

	var empty GeminiChatResponse
	require.NoError(t, kitutil.Unmarshal([]byte(`{"candidates":[],"usageMetadata":{}}`), &empty))
	assert.True(t, empty.HasUsageMetadata)
	require.NotNil(t, empty.GetUsageMetadata())
	assert.False(t, HasGeminiUsageMetadataTokens(empty.GetUsageMetadata()))

	var populated GeminiChatResponse
	require.NoError(t, kitutil.Unmarshal([]byte(`{"candidates":[],"usageMetadata":{"promptTokenCount":3}}`), &populated))
	assert.True(t, populated.HasUsageMetadata)
	require.NotNil(t, populated.GetUsageMetadata())
	assert.True(t, HasGeminiUsageMetadataTokens(populated.GetUsageMetadata()))
}

func TestGeminiChatResponseMarshalKeepsUsageMetadataField(t *testing.T) {
	data, err := kitutil.Marshal(GeminiChatResponse{})
	require.NoError(t, err)
	assert.Contains(t, string(data), `"usageMetadata"`)
}

// A toolCall part is read for tool billing only: it must not reach an upstream
// request or a client response when the part is serialized again.
func TestGeminiPartReadsServerToolCallWithoutSerializingIt(t *testing.T) {
	var part GeminiPart
	require.NoError(t, kitutil.Unmarshal([]byte(`{"toolCall":{"toolType":"GOOGLE_SEARCH_WEB","args":{"queries":["go release"]},"id":"c1"},"thoughtSignature":"c2ln"}`), &part))

	require.NotNil(t, part.ToolCall)
	assert.Equal(t, "GOOGLE_SEARCH_WEB", part.ToolCall.ToolType)
	assert.JSONEq(t, `{"queries":["go release"]}`, string(part.ToolCall.Args))

	encoded, err := kitutil.Marshal(part)
	require.NoError(t, err)
	assert.JSONEq(t, `{"thoughtSignature":"c2ln"}`, string(encoded))
}
