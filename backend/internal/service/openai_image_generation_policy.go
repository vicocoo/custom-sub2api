package service

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/tidwall/gjson"
)

type openAIImageGenerationSanitizeResult struct {
	Body    []byte
	Changed bool
	Blocked bool
	Message string
	Reason  string
}

type OpenAIImageGenerationSanitizeResult = openAIImageGenerationSanitizeResult

func SanitizeDisabledOpenAIImageGenerationToolsBytes(endpoint string, requestedModel string, body []byte, allowImageGeneration bool) (OpenAIImageGenerationSanitizeResult, error) {
	return sanitizeDisabledOpenAIImageGenerationToolsBytes(endpoint, requestedModel, body, allowImageGeneration)
}

func sanitizeDisabledOpenAIImageGenerationToolsBytes(endpoint string, requestedModel string, body []byte, allowImageGeneration bool) (openAIImageGenerationSanitizeResult, error) {
	result := openAIImageGenerationSanitizeResult{Body: body}
	if allowImageGeneration || !isOpenAIResponsesSanitizerEndpoint(endpoint) || len(body) == 0 {
		return result, nil
	}
	if !gjson.ValidBytes(body) {
		return result, nil
	}

	var reqBody map[string]any
	if err := json.Unmarshal(body, &reqBody); err != nil {
		return result, err
	}
	mapResult := sanitizeDisabledOpenAIImageGenerationToolsMap(endpoint, requestedModel, reqBody, allowImageGeneration)
	result.Blocked = mapResult.Blocked
	result.Message = mapResult.Message
	result.Reason = mapResult.Reason
	if !mapResult.Changed {
		return result, nil
	}
	rebuilt, err := json.Marshal(reqBody)
	if err != nil {
		return result, err
	}
	result.Body = rebuilt
	result.Changed = true
	return result, nil
}

func sanitizeDisabledOpenAIImageGenerationToolsMap(endpoint string, requestedModel string, reqBody map[string]any, allowImageGeneration bool) openAIImageGenerationSanitizeResult {
	result := openAIImageGenerationSanitizeResult{}
	if allowImageGeneration || !isOpenAIResponsesSanitizerEndpoint(endpoint) || reqBody == nil {
		return result
	}
	if isOpenAIImageGenerationModel(requestedModel) || isOpenAIImageGenerationModel(firstNonEmptyString(reqBody["model"])) {
		result.Blocked = true
		result.Message = ImageGenerationPermissionMessage()
		result.Reason = "image_model"
		return result
	}
	if openAIAnyToolChoiceSelectsImageGeneration(reqBody["tool_choice"]) {
		result.Blocked = true
		result.Message = ImageGenerationPermissionMessage()
		result.Reason = "image_tool_choice"
		return result
	}
	if !removeOpenAIResponsesImageGenerationTools(reqBody) {
		return result
	}
	result.Changed = true
	if openAIResponsesToolChoiceRequiresUnavailableTool(reqBody) {
		result.Blocked = true
		result.Message = "tool_choice requires a tool, but image_generation is disabled for this group"
		result.Reason = "required_tool_choice_without_tools"
	}
	return result
}

func isOpenAIResponsesSanitizerEndpoint(endpoint string) bool {
	switch normalizeImageGenerationEndpoint(endpoint) {
	case openAIResponsesEndpoint, openAIResponsesCompactEndpoint:
		return true
	default:
		return false
	}
}

func removeOpenAIResponsesImageGenerationTools(reqBody map[string]any) bool {
	rawTools, ok := reqBody["tools"]
	if !ok || rawTools == nil {
		return false
	}
	tools, ok := rawTools.([]any)
	if !ok {
		return false
	}

	kept := make([]any, 0, len(tools))
	removed := false
	for _, rawTool := range tools {
		toolMap, ok := rawTool.(map[string]any)
		if ok && strings.TrimSpace(firstNonEmptyString(toolMap["type"])) == "image_generation" {
			removed = true
			continue
		}
		kept = append(kept, rawTool)
	}
	if !removed {
		return false
	}
	if len(kept) == 0 {
		delete(reqBody, "tools")
		if toolChoiceCanBeDroppedWhenNoTools(reqBody["tool_choice"]) {
			delete(reqBody, "tool_choice")
		}
		return true
	}
	reqBody["tools"] = kept
	return true
}

func toolChoiceCanBeDroppedWhenNoTools(choice any) bool {
	switch v := choice.(type) {
	case nil:
		return false
	case string:
		choice := strings.TrimSpace(v)
		return choice == "" || choice == "auto" || choice == "none"
	}
	return false
}

func openAIResponsesToolChoiceRequiresUnavailableTool(reqBody map[string]any) bool {
	rawTools, hasTools := reqBody["tools"]
	if hasTools && rawTools != nil {
		if tools, ok := rawTools.([]any); ok && len(tools) > 0 {
			return false
		}
	}
	choice, ok := reqBody["tool_choice"].(string)
	return ok && strings.TrimSpace(choice) == "required"
}

func openAIImageGenerationPolicyError(message string) error {
	if strings.TrimSpace(message) == "" {
		message = ImageGenerationPermissionMessage()
	}
	return errors.New(message)
}
