package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"walle-agent/internal/storage"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

const (
	codexResponseItemsKey = "walle.codex.response_items"
	maxCodexSSEEventBytes = 8 << 20
)

// CodexResponsesModel 实现 Eino ToolCallingChatModel 的 Codex Responses 适配器。
type CodexResponsesModel struct {
	providerID  string
	modelID     string
	baseURL     string
	effort      string
	meta        ModelMeta
	credentials *CredentialManager
	client      *http.Client
	tools       []*schema.ToolInfo
}

var _ model.ToolCallingChatModel = (*CodexResponsesModel)(nil)

func newCodexResponsesModel(p *storage.Provider, meta ModelMeta, effort string, credentials *CredentialManager, client *http.Client) *CodexResponsesModel {
	return &CodexResponsesModel{providerID: p.ID, modelID: meta.ID, baseURL: p.BaseURL, effort: effort, meta: meta, credentials: credentials, client: client}
}

// WithTools 返回绑定了本地函数工具的新实例，不修改接收者。
func (m *CodexResponsesModel) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	clone := *m
	clone.tools = append([]*schema.ToolInfo(nil), tools...)
	return &clone, nil
}

// Generate 复用同一 SSE 实现并汇总，避免维护两套协议。
func (m *CodexResponsesModel) Generate(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	reader, err := m.Stream(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	return schema.ConcatMessageStream(reader)
}

// Stream 发送 Responses 请求并在 401 且尚未输出时刷新 token 重试一次。
func (m *CodexResponsesModel) Stream(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	options := model.GetCommonOptions(&model.Options{Tools: m.tools}, opts...)
	body, err := m.buildRequest(input, options)
	if err != nil {
		return nil, err
	}
	response, err := m.doRequest(ctx, body, false)
	if err != nil {
		return nil, err
	}
	reader, writer := schema.Pipe[*schema.Message](64)
	go m.pump(ctx, response, writer)
	return reader, nil
}

func (m *CodexResponsesModel) doRequest(ctx context.Context, body []byte, retried bool) (*http.Response, error) {
	credential, err := m.credentials.EnsureFresh(ctx, m.providerID, retried)
	if err != nil {
		if errors.Is(err, ErrOAuthRefreshRequired) || errors.Is(err, ErrOAuthAccountMismatch) {
			return nil, &ClassifiedError{Code: ErrorAuth, Message: "登录已失效，请重新授权", Err: err}
		}
		return nil, err
	}
	endpoint := strings.TrimRight(m.baseURL, "/") + "/responses"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造 Codex 请求: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	setCodexHeaders(req, credential, m.credentials.Endpoints())
	response, err := m.client.Do(req)
	if err != nil {
		return nil, ClassifyError(err)
	}
	if response.StatusCode == http.StatusUnauthorized && !retried {
		_ = response.Body.Close()
		return m.doRequest(ctx, body, true)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		defer response.Body.Close()
		raw, _ := io.ReadAll(io.LimitReader(response.Body, maxOAuthResponseBytes))
		return nil, classifyCodexHTTPError(response.StatusCode, raw)
	}
	if response.Body == nil {
		return nil, &ClassifiedError{Code: ErrorNetwork, Message: "模型服务连接失败，请检查网络后重试。", Retryable: true, Err: errors.New("empty response body")}
	}
	return response, nil
}

func (m *CodexResponsesModel) buildRequest(input []*schema.Message, options *model.Options) ([]byte, error) {
	if options.Model != nil && *options.Model != m.modelID {
		return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "模型请求参数无效，请检查模型配置。", Err: errors.New("model override rejected")}
	}
	if options.Temperature != nil || options.TopP != nil || len(options.Stop) > 0 || len(options.DeferredTools) > 0 || options.ToolSearchTool != nil || options.AgenticToolChoice != nil {
		return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "当前 Codex 账户不支持这项采样参数。", Err: errors.New("unsupported Codex option")}
	}
	items, err := mapCodexInput(input)
	if err != nil {
		return nil, err
	}
	tools := options.Tools
	if tools == nil {
		tools = m.tools
	}
	if len(options.AllowedToolNames) > 0 {
		allowed := make(map[string]bool, len(options.AllowedToolNames))
		for _, name := range options.AllowedToolNames {
			allowed[name] = true
		}
		filtered := make([]*schema.ToolInfo, 0, len(tools))
		for _, tool := range tools {
			if tool != nil && allowed[tool.Name] {
				filtered = append(filtered, tool)
			}
		}
		tools = filtered
	}
	request := map[string]any{
		"model":   m.modelID,
		"stream":  true,
		"input":   items,
		"store":   false,
		"include": []string{"reasoning.encrypted_content"},
	}
	if len(tools) > 0 {
		definitions, err := mapCodexTools(tools)
		if err != nil {
			return nil, err
		}
		choice := "auto"
		if options.ToolChoice != nil {
			switch *options.ToolChoice {
			case schema.ToolChoiceForbidden:
				choice = "none"
			case schema.ToolChoiceForced:
				choice = "required"
			case schema.ToolChoiceAllowed:
				choice = "auto"
			default:
				return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "当前 Codex 账户不支持该工具选择模式。", Err: errors.New("unsupported tool choice")}
			}
		}
		request["tools"] = definitions
		request["tool_choice"] = choice
		request["parallel_tool_calls"] = true
	}
	if containsString(m.meta.Capabilities, "reasoning") || len(m.meta.ReasoningEfforts) > 0 {
		reasoning := map[string]any{}
		if m.effort != "" {
			reasoning["effort"] = m.effort
		}
		if m.meta.ReasoningSummary {
			reasoning["summary"] = "auto"
		}
		if len(reasoning) > 0 {
			request["reasoning"] = reasoning
		}
	}
	if options.MaxTokens != nil {
		if *options.MaxTokens <= 0 {
			return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "模型输出上限必须大于零。", Err: errors.New("invalid max tokens")}
		}
		request["max_output_tokens"] = *options.MaxTokens
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("序列化 Codex 请求: %w", err)
	}
	return encoded, nil
}

func mapCodexInput(messages []*schema.Message) ([]map[string]any, error) {
	items := make([]map[string]any, 0, len(messages))
	for _, message := range messages {
		if message == nil {
			continue
		}
		if native, ok := nativeCodexItems(message.Extra); ok {
			items = append(items, native...)
			continue
		}
		switch message.Role {
		case schema.System:
			items = append(items, codexMessage("developer", []any{codexTextPart("input_text", message.Content)}))
		case schema.User:
			content, err := codexUserContent(message)
			if err != nil {
				return nil, err
			}
			items = append(items, codexMessage("user", content))
		case schema.Assistant:
			if message.Content != "" {
				items = append(items, codexMessage("assistant", []any{codexTextPart("output_text", message.Content)}))
			}
			for _, call := range message.ToolCalls {
				if call.ID == "" || call.Function.Name == "" {
					return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "会话中的工具调用信息不完整，请重新选择模型后继续。", Err: errors.New("invalid tool call history")}
				}
				items = append(items, map[string]any{"type": "function_call", "call_id": call.ID, "name": call.Function.Name, "arguments": call.Function.Arguments})
			}
		case schema.Tool:
			if message.ToolCallID == "" {
				return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "会话中的工具结果缺少调用标识。", Err: errors.New("missing tool call id")}
			}
			items = append(items, map[string]any{"type": "function_call_output", "call_id": message.ToolCallID, "output": message.Content})
		default:
			return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "会话包含当前模型不支持的消息类型。", Err: fmt.Errorf("unsupported role %s", message.Role)}
		}
	}
	return items, nil
}

func codexUserContent(message *schema.Message) ([]any, error) {
	if len(message.UserInputMultiContent) == 0 {
		if message.Content == "" {
			return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "用户消息不能为空。", Err: errors.New("empty user message")}
		}
		return []any{codexTextPart("input_text", message.Content)}, nil
	}
	content := make([]any, 0, len(message.UserInputMultiContent))
	for _, part := range message.UserInputMultiContent {
		switch part.Type {
		case schema.ChatMessagePartTypeText:
			if part.Text != "" {
				content = append(content, codexTextPart("input_text", part.Text))
			}
		case schema.ChatMessagePartTypeImageURL:
			image, err := codexImagePart(part.Image)
			if err != nil {
				return nil, err
			}
			content = append(content, image)
		default:
			return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "当前 Codex 账户仅支持文本和图片输入。", Err: fmt.Errorf("unsupported input part %s", part.Type)}
		}
	}
	if len(content) == 0 {
		return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "用户消息不能为空。", Err: errors.New("empty multimodal message")}
	}
	return content, nil
}

func codexImagePart(image *schema.MessageInputImage) (map[string]any, error) {
	if image == nil {
		return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "图片输入缺少内容。", Err: errors.New("empty image")}
	}
	var value string
	switch {
	case image.Base64Data != nil && *image.Base64Data != "":
		mime := image.MIMEType
		if mime == "" {
			mime = "image/png"
		}
		value = "data:" + mime + ";base64," + *image.Base64Data
	case image.URL != nil && strings.HasPrefix(*image.URL, "data:"):
		value = *image.URL
	default:
		return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "Codex 账户只接受本地图片数据，不接受远程图片地址。", Err: errors.New("remote image rejected")}
	}
	detail := string(image.Detail)
	if detail == "" {
		detail = "auto"
	}
	return map[string]any{"type": "input_image", "image_url": value, "detail": detail}, nil
}

func codexMessage(role string, content []any) map[string]any {
	return map[string]any{"type": "message", "role": role, "content": content}
}

func codexTextPart(kind, text string) map[string]any {
	return map[string]any{"type": kind, "text": text}
}

func mapCodexTools(tools []*schema.ToolInfo) ([]map[string]any, error) {
	definitions := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		if tool == nil || strings.TrimSpace(tool.Name) == "" {
			return nil, &ClassifiedError{Code: ErrorInvalidRequest, Message: "工具定义缺少名称。", Err: errors.New("invalid tool")}
		}
		parameters := map[string]any{"type": "object", "properties": map[string]any{}}
		if tool.ParamsOneOf != nil {
			jsonSchema, err := tool.ParamsOneOf.ToJSONSchema()
			if err != nil {
				return nil, fmt.Errorf("解析工具参数 schema: %w", err)
			}
			raw, err := json.Marshal(jsonSchema)
			if err != nil {
				return nil, fmt.Errorf("序列化工具参数 schema: %w", err)
			}
			if err := json.Unmarshal(raw, &parameters); err != nil {
				return nil, fmt.Errorf("解析工具参数 schema: %w", err)
			}
		}
		definition := map[string]any{"type": "function", "name": tool.Name, "parameters": parameters}
		if tool.Desc != "" {
			definition["description"] = tool.Desc
		}
		definitions = append(definitions, definition)
	}
	return definitions, nil
}

func nativeCodexItems(extra map[string]any) ([]map[string]any, bool) {
	if extra == nil {
		return nil, false
	}
	value, ok := extra[codexResponseItemsKey]
	if !ok {
		return nil, false
	}
	switch items := value.(type) {
	case []map[string]any:
		return append([]map[string]any(nil), items...), true
	case []any:
		result := make([]map[string]any, 0, len(items))
		for _, item := range items {
			if object, ok := item.(map[string]any); ok {
				result = append(result, object)
			}
		}
		return result, true
	default:
		return nil, false
	}
}

type codexStreamEvent struct {
	Type        string          `json:"type"`
	Delta       string          `json:"delta"`
	ItemID      string          `json:"item_id"`
	CallID      string          `json:"call_id"`
	OutputIndex *int            `json:"output_index"`
	Item        json.RawMessage `json:"item"`
	Response    json.RawMessage `json:"response"`
	Error       json.RawMessage `json:"error"`
}

type codexToolState struct {
	index     int
	id        string
	itemID    string
	name      string
	deltaSeen bool
	announced bool
}

type codexStreamState struct {
	tools     map[int]*codexToolState
	itemIndex map[string]int
	native    []map[string]any
	textSeen  bool
	toolSeen  bool
}

func (m *CodexResponsesModel) pump(ctx context.Context, response *http.Response, writer *schema.StreamWriter[*schema.Message]) {
	defer writer.Close()
	defer response.Body.Close()
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 64*1024), maxCodexSSEEventBytes)
	state := &codexStreamState{tools: make(map[int]*codexToolState), itemIndex: make(map[string]int)}
	var dataLines []string
	eventBytes := 0
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			if len(dataLines) > 0 {
				terminal, err := m.consumeEvent(ctx, strings.Join(dataLines, "\n"), state, writer)
				if err != nil {
					writer.Send(nil, err)
					return
				}
				if terminal {
					return
				}
			}
			dataLines = dataLines[:0]
			eventBytes = 0
			continue
		}
		if strings.HasPrefix(line, "data:") {
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			eventBytes += len(data) + 1
			if eventBytes > maxCodexSSEEventBytes {
				writer.Send(nil, &ClassifiedError{Code: ErrorNetwork, Message: "模型服务返回的数据超出限制，请稍后重试。", Err: errors.New("codex SSE event too large")})
				return
			}
			dataLines = append(dataLines, data)
		}
	}
	if err := ctx.Err(); err != nil {
		writer.Send(nil, err)
		return
	}
	if err := scanner.Err(); err != nil {
		writer.Send(nil, &ClassifiedError{Code: ErrorNetwork, Message: "模型服务连接失败，请检查网络后重试。", Retryable: true, Err: err})
		return
	}
	writer.Send(nil, &ClassifiedError{Code: ErrorNetwork, Message: "模型回复在完成前中断，请检查网络后继续。", Retryable: true, Err: errors.New("stream closed before response.completed")})
}

func (m *CodexResponsesModel) consumeEvent(ctx context.Context, data string, state *codexStreamState, writer *schema.StreamWriter[*schema.Message]) (bool, error) {
	if strings.TrimSpace(data) == "[DONE]" {
		return false, &ClassifiedError{Code: ErrorNetwork, Message: "模型回复在完成前中断，请检查网络后继续。", Retryable: true, Err: errors.New("stream done before response.completed")}
	}
	var event codexStreamEvent
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		return false, &ClassifiedError{Code: ErrorNetwork, Message: "模型服务返回了无法解析的数据，请稍后重试。", Err: err}
	}
	switch event.Type {
	case "response.output_text.delta":
		if event.Delta != "" {
			state.textSeen = true
			writer.Send(&schema.Message{Role: schema.Assistant, Content: event.Delta}, nil)
		}
	case "response.reasoning_summary_text.delta":
		if event.Delta != "" {
			writer.Send(&schema.Message{Role: schema.Assistant, ReasoningContent: event.Delta}, nil)
		}
	case "response.output_item.added":
		m.handleToolAdded(event, state, writer)
	case "response.function_call_arguments.delta":
		m.handleToolDelta(event, state, writer)
	case "response.output_item.done":
		m.handleItemDone(event, state, writer)
	case "response.completed":
		response := decodeCodexObject(event.Response)
		if output, ok := response["output"].([]any); ok && len(output) > 0 {
			state.native = codexObjectSlice(output)
		}
		usage := codexUsage(response["usage"])
		finish := "stop"
		if state.toolSeen || containsCodexFunctionCall(state.native) {
			finish = "tool_calls"
		}
		writer.Send(m.finalMessage(finish, usage, state.native), nil)
		return true, nil
	case "response.incomplete":
		response := decodeCodexObject(event.Response)
		usage := codexUsage(response["usage"])
		writer.Send(m.finalMessage("length", usage, state.native), nil)
		return true, &ClassifiedError{Code: ErrorIncomplete, Message: "模型回复未完整完成，已保留当前内容。", Err: errors.New("response.incomplete")}
	case "response.failed":
		return true, classifyCodexStreamError(event)
	case "error":
		return true, classifyCodexStreamError(event)
	}
	return false, nil
}

func (m *CodexResponsesModel) handleToolAdded(event codexStreamEvent, state *codexStreamState, writer *schema.StreamWriter[*schema.Message]) {
	item := decodeCodexObject(event.Item)
	if codexString(item["type"]) != "function_call" {
		return
	}
	index := codexEventIndex(event, len(state.tools))
	tool := &codexToolState{index: index, id: codexString(item["call_id"]), itemID: codexString(item["id"]), name: codexString(item["name"]), announced: true}
	state.tools[index] = tool
	if tool.itemID != "" {
		state.itemIndex[tool.itemID] = index
	}
	state.toolSeen = true
	writer.Send(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{codexToolCall(tool, "")}}, nil)
}

func (m *CodexResponsesModel) handleToolDelta(event codexStreamEvent, state *codexStreamState, writer *schema.StreamWriter[*schema.Message]) {
	index := codexEventIndex(event, 0)
	if event.OutputIndex == nil && event.ItemID != "" {
		if known, ok := state.itemIndex[event.ItemID]; ok {
			index = known
		}
	}
	tool := state.tools[index]
	if tool == nil {
		tool = &codexToolState{index: index, id: event.CallID, itemID: event.ItemID}
		state.tools[index] = tool
	}
	if tool.itemID == "" {
		tool.itemID = event.ItemID
	}
	if tool.id == "" {
		tool.id = event.CallID
	}
	if !tool.announced {
		tool.announced = true
		writer.Send(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{codexToolCall(tool, "")}}, nil)
	}
	tool.deltaSeen = true
	state.toolSeen = true
	writer.Send(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{Index: intPointer(index), Type: "function", Function: schema.FunctionCall{Arguments: event.Delta}}}}, nil)
}

func (m *CodexResponsesModel) handleItemDone(event codexStreamEvent, state *codexStreamState, writer *schema.StreamWriter[*schema.Message]) {
	item := decodeCodexObject(event.Item)
	if len(item) == 0 {
		return
	}
	state.native = append(state.native, item)
	switch codexString(item["type"]) {
	case "function_call":
		index := codexEventIndex(event, len(state.tools))
		if event.OutputIndex == nil {
			if known, ok := state.itemIndex[codexString(item["id"])]; ok {
				index = known
			}
		}
		tool := state.tools[index]
		if tool == nil {
			tool = &codexToolState{index: index}
			state.tools[index] = tool
		}
		previousID, previousName := tool.id, tool.name
		if id := codexString(item["call_id"]); id != "" {
			tool.id = id
		}
		if id := codexString(item["id"]); id != "" {
			tool.itemID = id
			state.itemIndex[id] = index
		}
		if name := codexString(item["name"]); name != "" {
			tool.name = name
		}
		arguments := ""
		if !tool.deltaSeen {
			arguments = codexString(item["arguments"])
		}
		call := codexToolCall(tool, arguments)
		if tool.announced {
			// Eino 拼接流片段时会连接 ID/name；已公布的元数据不得在 done 事件中再次发送。
			if previousID != "" {
				call.ID = ""
			}
			if previousName != "" {
				call.Function.Name = ""
			}
			call.Extra = nil
		}
		if !tool.announced || call.ID != "" || call.Function.Name != "" || arguments != "" {
			writer.Send(&schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{call}}, nil)
		}
		tool.announced = true
		state.toolSeen = true
	case "message":
		if !state.textSeen {
			if text := codexItemText(item); text != "" {
				state.textSeen = true
				writer.Send(&schema.Message{Role: schema.Assistant, Content: text}, nil)
			}
		}
	}
}

func (m *CodexResponsesModel) finalMessage(finish string, usage *schema.TokenUsage, native []map[string]any) *schema.Message {
	message := &schema.Message{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{FinishReason: finish, Usage: usage}}
	if len(native) > 0 {
		message.Extra = map[string]any{codexResponseItemsKey: native}
	}
	return message
}

func codexToolCall(tool *codexToolState, arguments string) schema.ToolCall {
	call := schema.ToolCall{Index: intPointer(tool.index), ID: tool.id, Type: "function", Function: schema.FunctionCall{Name: tool.name, Arguments: arguments}}
	if tool.itemID != "" {
		call.Extra = map[string]any{"codex.item_id": tool.itemID}
	}
	return call
}

func intPointer(value int) *int { return &value }

func codexEventIndex(event codexStreamEvent, fallback int) int {
	if event.OutputIndex != nil && *event.OutputIndex >= 0 {
		return *event.OutputIndex
	}
	return fallback
}

func decodeCodexObject(raw json.RawMessage) map[string]any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var value map[string]any
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return value
}

func codexString(value any) string {
	text, _ := value.(string)
	return text
}

func codexObjectSlice(values []any) []map[string]any {
	result := make([]map[string]any, 0, len(values))
	for _, value := range values {
		if object, ok := value.(map[string]any); ok {
			result = append(result, object)
		}
	}
	return result
}

func codexItemText(item map[string]any) string {
	content, _ := item["content"].([]any)
	var builder strings.Builder
	for _, value := range content {
		part, _ := value.(map[string]any)
		if codexString(part["type"]) == "output_text" {
			builder.WriteString(codexString(part["text"]))
		}
	}
	return builder.String()
}

func containsCodexFunctionCall(items []map[string]any) bool {
	for _, item := range items {
		if codexString(item["type"]) == "function_call" {
			return true
		}
	}
	return false
}

func codexUsage(value any) *schema.TokenUsage {
	usage, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	result := &schema.TokenUsage{}
	result.PromptTokens = int(codexInt64(usage["input_tokens"]))
	result.CompletionTokens = int(codexInt64(usage["output_tokens"]))
	result.TotalTokens = int(codexInt64(usage["total_tokens"]))
	if details, ok := usage["input_tokens_details"].(map[string]any); ok {
		result.PromptTokenDetails.CachedTokens = int(codexInt64(details["cached_tokens"]))
		result.PromptTokenDetails.CacheWriteTokens = int(codexInt64(details["cache_write_tokens"]))
	}
	if details, ok := usage["output_tokens_details"].(map[string]any); ok {
		result.CompletionTokensDetails.ReasoningTokens = int(codexInt64(details["reasoning_tokens"]))
	}
	return result
}

func codexInt64(value any) int64 {
	switch number := value.(type) {
	case float64:
		return int64(number)
	case json.Number:
		parsed, _ := number.Int64()
		return parsed
	case int64:
		return number
	case int:
		return int64(number)
	default:
		return 0
	}
}

func classifyCodexHTTPError(status int, raw []byte) error {
	var payload struct {
		Error json.RawMessage `json:"error"`
	}
	_ = json.Unmarshal(raw, &payload)
	code := tokenErrorCode(raw)
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &ClassifiedError{Code: ErrorAuth, Message: "登录已失效，请重新授权", Err: fmt.Errorf("codex upstream status %d", status)}
	case http.StatusPaymentRequired:
		return &ClassifiedError{Code: ErrorQuota, Message: "模型账户余额或可用额度不足，请检查账户。", Err: fmt.Errorf("codex upstream status %d", status)}
	case http.StatusTooManyRequests:
		return &ClassifiedError{Code: ErrorRateLimit, Message: "请求过于频繁，请稍后重试。", Retryable: true, Err: fmt.Errorf("codex upstream status %d", status)}
	case http.StatusNotFound:
		return &ClassifiedError{Code: ErrorModelNotFound, Message: "模型不存在，请检查模型配置。", Err: fmt.Errorf("codex upstream status %d", status)}
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return &ClassifiedError{Code: ErrorInvalidRequest, Message: "模型请求参数无效，请检查模型配置。", Err: fmt.Errorf("codex upstream status %d: %s", status, code)}
	default:
		if status >= 500 {
			return &ClassifiedError{Code: ErrorServer, Message: "模型服务暂时不可用，请稍后重试。", Retryable: true, Err: fmt.Errorf("codex upstream status %d", status)}
		}
		return &ClassifiedError{Code: ErrorInvalidRequest, Message: "模型请求失败，请检查模型配置。", Err: fmt.Errorf("codex upstream status %d", status)}
	}
}

func classifyCodexStreamError(event codexStreamEvent) error {
	response := decodeCodexObject(event.Response)
	errorObject := decodeCodexObject(event.Error)
	if responseError, ok := response["error"].(map[string]any); ok {
		errorObject = responseError
	}
	code := strings.ToLower(codexString(errorObject["code"]))
	switch {
	case strings.Contains(code, "rate_limit") || code == "slow_down":
		return &ClassifiedError{Code: ErrorRateLimit, Message: "请求过于频繁，请稍后重试。", Retryable: true, Err: errors.New(code)}
	case strings.Contains(code, "quota") || strings.Contains(code, "insufficient"):
		return &ClassifiedError{Code: ErrorQuota, Message: "模型账户余额或可用额度不足，请检查账户。", Err: errors.New(code)}
	case strings.Contains(code, "auth") || strings.Contains(code, "permission") || strings.Contains(code, "unauthorized"):
		return &ClassifiedError{Code: ErrorAuth, Message: "登录已失效，请重新授权", Err: errors.New(code)}
	case strings.Contains(code, "invalid") || strings.Contains(code, "parameter"):
		return &ClassifiedError{Code: ErrorInvalidRequest, Message: "模型请求参数无效，请检查模型配置。", Err: errors.New(code)}
	default:
		return &ClassifiedError{Code: ErrorServer, Message: "模型服务暂时不可用，请稍后重试。", Retryable: true, Err: errors.New(code)}
	}
}
