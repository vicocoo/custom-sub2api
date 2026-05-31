package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestSanitizeDisabledOpenAIImageGenerationToolsBytes_StripsPassiveTool(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","tools":[{"type":"image_generation"},{"type":"function","name":"lookup"}],"tool_choice":"auto"}`)

	result, err := sanitizeDisabledOpenAIImageGenerationToolsBytes(openAIResponsesEndpoint, "gpt-5.4", body, false)

	require.NoError(t, err)
	require.True(t, result.Changed)
	require.False(t, result.Blocked)
	require.False(t, gjson.GetBytes(result.Body, `tools.#(type=="image_generation")`).Exists())
	require.Equal(t, "function", gjson.GetBytes(result.Body, "tools.0.type").String())
	require.Equal(t, "lookup", gjson.GetBytes(result.Body, "tools.0.name").String())
	require.Equal(t, "auto", gjson.GetBytes(result.Body, "tool_choice").String())
}

func TestSanitizeDisabledOpenAIImageGenerationToolsBytes_DropsEmptyToolsAndAutoChoice(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","tools":[{"type":"image_generation"}],"tool_choice":"auto"}`)

	result, err := sanitizeDisabledOpenAIImageGenerationToolsBytes(openAIResponsesEndpoint, "gpt-5.4", body, false)

	require.NoError(t, err)
	require.True(t, result.Changed)
	require.False(t, result.Blocked)
	require.False(t, gjson.GetBytes(result.Body, "tools").Exists())
	require.False(t, gjson.GetBytes(result.Body, "tool_choice").Exists())

	second, err := sanitizeDisabledOpenAIImageGenerationToolsBytes(openAIResponsesEndpoint, "gpt-5.4", result.Body, false)
	require.NoError(t, err)
	require.False(t, second.Changed)
	require.False(t, second.Blocked)
	require.Equal(t, string(result.Body), string(second.Body))
}

func TestSanitizeDisabledOpenAIImageGenerationToolsBytes_BlocksRequiredChoiceWithoutRemainingTools(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","tools":[{"type":"image_generation"}],"tool_choice":"required"}`)

	result, err := sanitizeDisabledOpenAIImageGenerationToolsBytes(openAIResponsesEndpoint, "gpt-5.4", body, false)

	require.NoError(t, err)
	require.True(t, result.Changed)
	require.True(t, result.Blocked)
	require.Equal(t, "required_tool_choice_without_tools", result.Reason)
	require.Contains(t, result.Message, "tool_choice requires a tool")
}

func TestSanitizeDisabledOpenAIImageGenerationToolsBytes_KeepsRequiredChoiceWithRemainingTool(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","tools":[{"type":"image_generation"},{"type":"function","name":"lookup"}],"tool_choice":"required"}`)

	result, err := sanitizeDisabledOpenAIImageGenerationToolsBytes(openAIResponsesEndpoint, "gpt-5.4", body, false)

	require.NoError(t, err)
	require.True(t, result.Changed)
	require.False(t, result.Blocked)
	require.Equal(t, "required", gjson.GetBytes(result.Body, "tool_choice").String())
	require.Equal(t, "function", gjson.GetBytes(result.Body, "tools.0.type").String())
}

func TestSanitizeDisabledOpenAIImageGenerationToolsBytes_BlocksExplicitImageIntent(t *testing.T) {
	tests := []struct {
		name  string
		model string
		body  []byte
	}{
		{
			name:  "image model",
			model: "gpt-image-2",
			body:  []byte(`{"model":"gpt-image-2","input":"draw"}`),
		},
		{
			name:  "image tool choice",
			model: "gpt-5.4",
			body:  []byte(`{"model":"gpt-5.4","tools":[{"type":"image_generation"}],"tool_choice":{"type":"image_generation"}}`),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := sanitizeDisabledOpenAIImageGenerationToolsBytes(openAIResponsesEndpoint, tt.model, tt.body, false)

			require.NoError(t, err)
			require.True(t, result.Blocked)
			require.Equal(t, ImageGenerationPermissionMessage(), result.Message)
		})
	}
}

func TestSanitizeDisabledOpenAIImageGenerationToolsBytes_SkipsAllowedOrNonResponsesRequests(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","tools":[{"type":"image_generation"}]}`)

	allowed, err := sanitizeDisabledOpenAIImageGenerationToolsBytes(openAIResponsesEndpoint, "gpt-5.4", body, true)
	require.NoError(t, err)
	require.False(t, allowed.Changed)
	require.False(t, allowed.Blocked)
	require.Equal(t, string(body), string(allowed.Body))

	nonResponses, err := sanitizeDisabledOpenAIImageGenerationToolsBytes("/v1/chat/completions", "gpt-5.4", body, false)
	require.NoError(t, err)
	require.False(t, nonResponses.Changed)
	require.False(t, nonResponses.Blocked)
	require.Equal(t, string(body), string(nonResponses.Body))
}
