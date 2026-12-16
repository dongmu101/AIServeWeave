// gemini.go implements the Gemini API's native front door — the protocol
// Google's genai SDKs and Gemini CLI speak — translated at the boundary into
// the same canonical runtime.ChatRequest/EmbeddingRequest every other front
// door produces, exactly as anthropic.go and ollama.go do:
//
//	POST /v1beta/models/{model}:generateContent
//	POST /v1beta/models/{model}:streamGenerateContent   (?alt=sse, or a JSON array)
//	POST /v1beta/models/{model}:embedContent
//	POST /v1beta/models/{model}:batchEmbedContents
//	POST /v1beta/models/{model}:countTokens              (501: no tokenizer here)
//	GET  /v1beta/models, GET /v1beta/models/{model}
//
// Only API version v1beta is served: it is what the genai SDKs and Gemini CLI
// use, and /v1/models already belongs to the OpenAI front door. Text, inline data, file URIs, function calls and
// function responses are converted; Gemini's built-in tools (googleSearch,
// codeExecution, …), cached content, multiple candidates and non-text output
// modalities are refused by name rather than silently dropped, matching
// anthropic.go's rule. Gemini calls a function by name and only optionally
// gives the call an id, so a call without one is given an id here and the
// function response that answers it is matched by name, in order.
//
// gemini.go 实现 Gemini API 的原生前门——Google genai SDK 与 Gemini CLI 使用的协议
// ——与 anthropic.go、ollama.go 一样在边界处转换成各前门共用的 canonical
// runtime.ChatRequest/EmbeddingRequest。只服务 v1beta 版本：genai SDK 与 Gemini CLI 用的
// 就是它，而 /v1/models 已归 OpenAI 前门所有。文本、内联数据、文件 URI、函数调用与函数结果会被转换；Gemini
// 的内置工具（googleSearch、codeExecution……）、缓存内容、多候选与非文本输出模态按名字
// 拒绝而非静默丢弃，与 anthropic.go 的规则一致。Gemini 按名字调用函数、调用 id 可有可无，
// 因此没有 id 的调用在这里补一个，回答它的函数结果按名字依次配对。
package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"AIServeWeave/common/runtime"
	"AIServeWeave/service/aiServeWeaveGateway/scheduler"
)

// Gemini model actions, the part of the path after the model's last colon.
// Gemini 模型动作，即路径中模型名最后一个冒号之后的部分。
const (
	geminiActionGenerate    = "generateContent"
	geminiActionStream      = "streamGenerateContent"
	geminiActionCountTokens = "countTokens"
	geminiActionEmbed       = "embedContent"
	geminiActionBatchEmbed  = "batchEmbedContents"
)

// geminiTarget splits a "{model}:{action}" path tail at its last colon, so a
// model whose own name has a colon ("qwen3:8b") still parses.
//
// geminiTarget 在最后一个冒号处拆分路径末段 "{model}:{action}"，因此名字本身带冒号的
// 模型（"qwen3:8b"）同样可以解析。
func geminiTarget(target string) (model, action string, ok bool) {
	i := strings.LastIndexByte(target, ':')
	if i <= 0 || i == len(target)-1 {
		return "", "", false
	}
	return target[:i], target[i+1:], true
}

// geminiPathAction reports the Gemini action a request path names, and
// whether the path belongs to this front door at all. The model list routes
// report an empty action.
//
// geminiPathAction 报告请求路径所指的 Gemini 动作，以及该路径是否属于本前门。模型列表
// 路由报告空动作。
func geminiPathAction(path string) (string, bool) {
	switch {
	case path == "/v1beta/models":
		return "", true
	case strings.HasPrefix(path, "/v1beta/models/"):
		_, action, ok := geminiTarget(path[len("/v1beta/models/"):])
		if !ok {
			return "", true
		}
		return action, true
	}
	return "", false
}

// -----------------------------------------------------------------------
// Error body
// -----------------------------------------------------------------------

type geminiErrorBody struct {
	Error geminiErrorJSON `json:"error"`
}

type geminiErrorJSON struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

// geminiStatus names the google.rpc status Gemini pairs with an HTTP status.
// geminiStatus 给出 Gemini 与某个 HTTP 状态码配对的 google.rpc 状态名。
func geminiStatus(code int) string {
	switch code {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusPaymentRequired, http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusNotImplemented:
		return "UNIMPLEMENTED"
	case http.StatusServiceUnavailable, http.StatusBadGateway:
		return "UNAVAILABLE"
	case http.StatusGatewayTimeout:
		return "DEADLINE_EXCEEDED"
	}
	return "INTERNAL"
}

// writeGeminiError writes a Gemini-shaped error body. message follows
// writeOpenAIError's rule: a fixed string per error class or a description of
// the caller's own mistake, never upstream error text.
//
// writeGeminiError 写出 Gemini 形状的错误体。message 遵循 writeOpenAIError 的规则：每类
// 错误一个固定字符串，或对调用方自身错误的描述，从不是上游错误文本。
func writeGeminiError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(geminiErrorBody{Error: geminiErrorJSON{Code: status, Message: message, Status: geminiStatus(status)}})
}

// handleGeminiDispatchError is handleDispatchError's Gemini-shaped
// counterpart, sharing dispatchErrorDetails's classification.
// handleGeminiDispatchError 是 handleDispatchError 的 Gemini 形状版本，共用
// dispatchErrorDetails 的分类。
func handleGeminiDispatchError(w http.ResponseWriter, logger *slog.Logger, err error) {
	status, _, code, message := dispatchErrorDetails(logger, err)
	noteDispatchError(w, code, err)
	setRetryAfter(w, err)
	writeGeminiError(w, status, message)
}

// -----------------------------------------------------------------------
// Request decoding
// -----------------------------------------------------------------------

// geminiOpaqueKeys are the fields whose values belong to the caller — function
// arguments and results, JSON schemas — so their own keys are never renamed.
// geminiOpaqueKeys 是值归调用方所有的字段——函数参数与结果、JSON Schema——它们内部的
// 键从不改名。
var geminiOpaqueKeys = map[string]bool{
	"args": true, "response": true, "parameters": true, "parametersJsonSchema": true,
	"responseSchema": true, "responseJsonSchema": true,
}

// geminiCamelKeys renames snake_case keys to camelCase throughout a decoded
// document, except inside geminiOpaqueKeys. Gemini's REST surface accepts both
// spellings — its own curl examples mix "system_instruction" with
// "generationConfig" — so the request structs only need the camelCase one.
//
// geminiCamelKeys 把解码后文档中的 snake_case 键改成 camelCase，geminiOpaqueKeys 内部
// 除外。Gemini 的 REST 接口两种写法都接受——它自己的 curl 示例就混用
// "system_instruction" 与 "generationConfig"——因此请求结构体只需声明 camelCase 一种。
func geminiCamelKeys(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			name := geminiCamel(k)
			if !geminiOpaqueKeys[name] {
				val = geminiCamelKeys(val)
			}
			out[name] = val
		}
		return out
	case []any:
		for i, val := range t {
			t[i] = geminiCamelKeys(val)
		}
		return t
	}
	return v
}

func geminiCamel(key string) string {
	if !strings.Contains(key, "_") || strings.HasPrefix(key, "_") {
		return key
	}
	var sb strings.Builder
	upper := false
	for _, r := range key {
		if r == '_' {
			upper = true
			continue
		}
		if upper && r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		upper = false
		sb.WriteRune(r)
	}
	return sb.String()
}

var errGeminiTrailingJSON = errors.New("multiple JSON values")

// decodeGeminiBody reads one JSON document of at most maxMessagesRequestBytes,
// normalizes its keys (see geminiCamelKeys) and decodes it into v. Numbers
// keep their exact text, so function arguments pass through unchanged.
//
// decodeGeminiBody 读取一个不超过 maxMessagesRequestBytes 的 JSON 文档，规范化其键
// （见 geminiCamelKeys）后解码进 v。数字保持原文，因此函数参数原样透传。
func decodeGeminiBody(w http.ResponseWriter, r *http.Request, v any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxMessagesRequestBytes))
	decoder.UseNumber()
	var doc any
	if err := decoder.Decode(&doc); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		if err == nil {
			err = errGeminiTrailingJSON
		}
		return err
	}
	normalized, err := json.Marshal(geminiCamelKeys(doc))
	if err != nil {
		return err
	}
	return json.Unmarshal(normalized, v)
}

// writeGeminiDecodeError answers a body decodeGeminiBody could not read.
// writeGeminiDecodeError 答复 decodeGeminiBody 无法读取的请求体。
func writeGeminiDecodeError(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		noteRequestErrorDetail(r.Context(), "Gemini request body exceeds the size limit")
		writeGeminiError(w, http.StatusRequestEntityTooLarge, "the request body exceeds the size limit")
		return
	}
	var wrongType *json.UnmarshalTypeError
	if errors.As(err, &wrongType) {
		writeGeminiError(w, http.StatusBadRequest, fmt.Sprintf("invalid value for field %q", wrongType.Field))
		return
	}
	writeGeminiError(w, http.StatusBadRequest, "the request body is not valid JSON")
}

// -----------------------------------------------------------------------
// Request wire types
// -----------------------------------------------------------------------

type geminiGenerateRequest struct {
	Contents          []geminiContent              `json:"contents"`
	SystemInstruction *geminiContent               `json:"systemInstruction,omitempty"`
	Tools             []map[string]json.RawMessage `json:"tools,omitempty"`
	ToolConfig        *geminiToolConfig            `json:"toolConfig,omitempty"`
	GenerationConfig  *geminiGenerationConfig      `json:"generationConfig,omitempty"`
	// SafetySettings has no counterpart on any backend here and is accepted
	// and ignored, like ollama.go's keep_alive.
	// SafetySettings 在这里的任何后端上都没有对应物，被接受并忽略，与 ollama.go 的
	// keep_alive 一样。
	SafetySettings json.RawMessage `json:"safetySettings,omitempty"`
	CachedContent  string          `json:"cachedContent,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

// geminiPart is one element of "parts", in both directions. Text is a pointer
// because an empty text part is still a text part.
// geminiPart 是 "parts" 的一个元素，两个方向通用。Text 用指针，因为空文本片段仍是文本片段。
type geminiPart struct {
	Text             *string                 `json:"text,omitempty"`
	Thought          bool                    `json:"thought,omitempty"`
	ThoughtSignature string                  `json:"thoughtSignature,omitempty"`
	InlineData       *geminiBlob             `json:"inlineData,omitempty"`
	FileData         *geminiFileData         `json:"fileData,omitempty"`
	FunctionCall     *geminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`

	ExecutableCode      json.RawMessage `json:"executableCode,omitempty"`
	CodeExecutionResult json.RawMessage `json:"codeExecutionResult,omitempty"`
	VideoMetadata       json.RawMessage `json:"videoMetadata,omitempty"`
}

type geminiBlob struct {
	MimeType    string `json:"mimeType"`
	Data        string `json:"data"`
	DisplayName string `json:"displayName,omitempty"`
}

type geminiFileData struct {
	MimeType    string `json:"mimeType,omitempty"`
	FileURI     string `json:"fileUri"`
	DisplayName string `json:"displayName,omitempty"`
}

type geminiFunctionCall struct {
	ID   string          `json:"id,omitempty"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type geminiFunctionResponse struct {
	ID       string          `json:"id,omitempty"`
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response,omitempty"`
	Parts    json.RawMessage `json:"parts,omitempty"`
}

type geminiFunctionDeclaration struct {
	Name                 string          `json:"name"`
	Description          string          `json:"description,omitempty"`
	Parameters           json.RawMessage `json:"parameters,omitempty"`
	ParametersJSONSchema json.RawMessage `json:"parametersJsonSchema,omitempty"`
}

type geminiToolConfig struct {
	FunctionCallingConfig *struct {
		Mode                 string   `json:"mode,omitempty"`
		AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
	} `json:"functionCallingConfig,omitempty"`
}

type geminiGenerationConfig struct {
	Temperature        *float64        `json:"temperature,omitempty"`
	TopP               *float64        `json:"topP,omitempty"`
	MaxOutputTokens    *int            `json:"maxOutputTokens,omitempty"`
	StopSequences      []string        `json:"stopSequences,omitempty"`
	Seed               *int64          `json:"seed,omitempty"`
	CandidateCount     *int            `json:"candidateCount,omitempty"`
	ResponseMimeType   string          `json:"responseMimeType,omitempty"`
	ResponseSchema     json.RawMessage `json:"responseSchema,omitempty"`
	ResponseJSONSchema json.RawMessage `json:"responseJsonSchema,omitempty"`
	ResponseModalities []string        `json:"responseModalities,omitempty"`
	SpeechConfig       json.RawMessage `json:"speechConfig,omitempty"`
	ImageConfig        json.RawMessage `json:"imageConfig,omitempty"`
	ThinkingConfig     *struct {
		IncludeThoughts bool   `json:"includeThoughts,omitempty"`
		ThinkingBudget  *int   `json:"thinkingBudget,omitempty"`
		ThinkingLevel   string `json:"thinkingLevel,omitempty"`
	} `json:"thinkingConfig,omitempty"`
	// TopK, PresencePenalty, FrequencyPenalty, logprobs and media resolution
	// have no field on the canonical request and are ignored, the treatment
	// ollama.go gives the backend knobs in its "options".
	// TopK、PresencePenalty、FrequencyPenalty、logprobs 与媒体分辨率在 canonical 请求上
	// 没有字段，被忽略——与 ollama.go 对 "options" 里后端旋钮的处理相同。
}

// -----------------------------------------------------------------------
// Request conversion
// -----------------------------------------------------------------------

// geminiConversion is a converted generateContent request plus the one choice
// that shapes the response rather than the request.
// geminiConversion 是转换后的 generateContent 请求，外加一个只影响响应形状的选择。
type geminiConversion struct {
	chat runtime.ChatRequest
	// includeThoughts renders the model's reasoning as thought parts; Gemini
	// leaves them out unless asked.
	// includeThoughts 把模型思考渲染为 thought 片段；Gemini 默认不返回，除非被要求。
	includeThoughts bool
}

// toRuntime converts req, addressed to model, into the canonical request.
// toRuntime 把发往 model 的 req 转换成 canonical 请求。
func (req geminiGenerateRequest) toRuntime(model string) (geminiConversion, error) {
	if req.CachedContent != "" {
		return geminiConversion{}, errors.New("cachedContent is not supported by this Gemini-compatible endpoint")
	}
	if len(req.Contents) == 0 {
		return geminiConversion{}, errors.New("contents must not be empty")
	}
	out := geminiConversion{chat: runtime.ChatRequest{Model: model}}
	if err := req.GenerationConfig.applyTo(&out); err != nil {
		return geminiConversion{}, err
	}

	tools, err := geminiTools(req.Tools)
	if err != nil {
		return geminiConversion{}, err
	}
	out.chat.Tools = tools
	if err := req.ToolConfig.applyTo(&out.chat); err != nil {
		return geminiConversion{}, err
	}

	if req.SystemInstruction != nil {
		var sb strings.Builder
		for i, p := range req.SystemInstruction.Parts {
			if p.Text == nil {
				return geminiConversion{}, fmt.Errorf("systemInstruction.parts[%d]: only text parts are supported", i)
			}
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(*p.Text)
		}
		if sb.Len() > 0 {
			out.chat.Messages = append(out.chat.Messages, runtime.ChatMessage{Role: "system", Content: sb.String()})
		}
	}

	conv := geminiCallLedger{}
	for i, c := range req.Contents {
		msgs, err := conv.content(c)
		if err != nil {
			return geminiConversion{}, fmt.Errorf("contents[%d]: %w", i, err)
		}
		out.chat.Messages = append(out.chat.Messages, msgs...)
	}
	return out, nil
}

// applyTo copies generation settings onto out, refusing the ones that ask for
// output this front door cannot produce. A nil receiver is a no-op.
// applyTo 把生成设置复制到 out 上，拒绝要求本前门无法产出的输出的那些设置。nil 接收者
// 什么也不做。
func (g *geminiGenerationConfig) applyTo(out *geminiConversion) error {
	if g == nil {
		return nil
	}
	if g.CandidateCount != nil && *g.CandidateCount > 1 {
		return errors.New("generationConfig.candidateCount greater than 1 is not supported by this Gemini-compatible endpoint")
	}
	for _, m := range g.ResponseModalities {
		if !strings.EqualFold(m, "TEXT") {
			return fmt.Errorf("generationConfig.responseModalities %q is not supported by this Gemini-compatible endpoint", m)
		}
	}
	if len(g.SpeechConfig) > 0 {
		return errors.New("generationConfig.speechConfig is not supported by this Gemini-compatible endpoint")
	}
	if len(g.ImageConfig) > 0 {
		return errors.New("generationConfig.imageConfig is not supported by this Gemini-compatible endpoint")
	}
	chat := &out.chat
	chat.Temperature, chat.TopP, chat.MaxTokens, chat.Stop, chat.Seed = g.Temperature, g.TopP, g.MaxOutputTokens, g.StopSequences, g.Seed

	switch strings.ToLower(g.ResponseMimeType) {
	case "", "text/plain":
		if len(g.ResponseSchema) > 0 || len(g.ResponseJSONSchema) > 0 {
			return errors.New(`generationConfig.responseSchema requires responseMimeType "application/json"`)
		}
	case "application/json":
		schema := g.ResponseJSONSchema
		if len(schema) == 0 && len(g.ResponseSchema) > 0 {
			converted, err := geminiOpenAPISchema(g.ResponseSchema)
			if err != nil {
				return fmt.Errorf("generationConfig.responseSchema: %w", err)
			}
			schema = converted
		}
		if len(schema) == 0 {
			chat.ResponseFormat = &runtime.ResponseFormat{Type: "json_object"}
		} else {
			chat.ResponseFormat = &runtime.ResponseFormat{Type: "json_schema", JSONSchema: &runtime.JSONSchemaFormat{Name: "response", Schema: schema}}
		}
	default:
		return fmt.Errorf("generationConfig.responseMimeType %q is not supported by this Gemini-compatible endpoint", g.ResponseMimeType)
	}

	if t := g.ThinkingConfig; t != nil {
		out.includeThoughts = t.IncludeThoughts
		reasoning, err := reasoningFromGemini(t.ThinkingBudget, t.ThinkingLevel)
		if err != nil {
			return err
		}
		chat.Reasoning = reasoning
	}
	return nil
}

// reasoningFromGemini reads thinkingConfig: a budget of 0 turns thinking off,
// -1 asks for the model's dynamic default, a positive budget is a budget; a
// level ("minimal"…"high", any case) is an effort. Both at once is the
// caller's mistake, as on Gemini itself.
//
// reasoningFromGemini 读取 thinkingConfig：预算 0 关闭思考，-1 要求模型的动态默认值，正数
// 即预算；档位（"minimal"…"high"，不区分大小写）即思考强度。两者同时给出是调用方的错误，
// 与 Gemini 自身一致。
func reasoningFromGemini(budget *int, level string) (*runtime.ReasoningConfig, error) {
	if strings.EqualFold(level, "THINKING_LEVEL_UNSPECIFIED") {
		level = ""
	}
	if budget != nil && level != "" {
		return nil, errors.New("generationConfig.thinkingConfig cannot set both thinkingBudget and thinkingLevel")
	}
	if level != "" {
		effort := strings.ToLower(level)
		switch effort {
		case runtime.ReasoningEffortMinimal, runtime.ReasoningEffortLow, runtime.ReasoningEffortMedium, runtime.ReasoningEffortHigh:
			return &runtime.ReasoningConfig{Enabled: true, Effort: effort}, nil
		}
		return nil, errors.New("generationConfig.thinkingConfig.thinkingLevel must be one of MINIMAL, LOW, MEDIUM, HIGH")
	}
	if budget == nil {
		return nil, nil
	}
	switch {
	case *budget == 0:
		return &runtime.ReasoningConfig{}, nil
	case *budget == -1:
		return &runtime.ReasoningConfig{Enabled: true}, nil
	case *budget > 0:
		return &runtime.ReasoningConfig{Enabled: true, BudgetTokens: *budget}, nil
	}
	return nil, errors.New("generationConfig.thinkingConfig.thinkingBudget must be -1, 0 or a positive number of tokens")
}

// geminiTools converts every functionDeclarations entry; any other tool kind
// (googleSearch, codeExecution, urlContext, …) runs on Google's side and is
// refused by name.
//
// geminiTools 转换每一个 functionDeclarations 条目；其他工具种类（googleSearch、
// codeExecution、urlContext……）运行在 Google 一侧，按名字拒绝。
func geminiTools(tools []map[string]json.RawMessage) ([]runtime.Tool, error) {
	var out []runtime.Tool
	for i, tool := range tools {
		for kind, raw := range tool {
			if kind != "functionDeclarations" {
				return nil, fmt.Errorf("tools[%d].%s is not supported by this Gemini-compatible endpoint; only functionDeclarations are", i, kind)
			}
			var decls []geminiFunctionDeclaration
			if err := json.Unmarshal(raw, &decls); err != nil {
				return nil, fmt.Errorf("tools[%d].functionDeclarations must be an array of function declarations", i)
			}
			for j, d := range decls {
				if d.Name == "" {
					return nil, fmt.Errorf("tools[%d].functionDeclarations[%d] requires \"name\"", i, j)
				}
				params := d.ParametersJSONSchema
				if len(params) == 0 && len(d.Parameters) > 0 {
					converted, err := geminiOpenAPISchema(d.Parameters)
					if err != nil {
						return nil, fmt.Errorf("tools[%d].functionDeclarations[%d].parameters: %w", i, j, err)
					}
					params = converted
				}
				if len(params) == 0 {
					params = json.RawMessage(`{"type":"object","properties":{}}`)
				}
				out = append(out, runtime.Tool{Type: "function", Function: runtime.FunctionDefinition{
					Name: d.Name, Description: d.Description, Parameters: params,
				}})
			}
		}
	}
	return out, nil
}

// geminiOpenAPISchema turns Gemini's OpenAPI-subset schema into JSON Schema
// the backends accept: Gemini spells types in upper case ("OBJECT"), JSON
// Schema in lower case. Only schema positions are visited, so a property that
// happens to be named "type" is left alone.
//
// geminiOpenAPISchema 把 Gemini 的 OpenAPI 子集 schema 转成后端接受的 JSON Schema：
// Gemini 的类型名大写（"OBJECT"），JSON Schema 小写。只访问 schema 位置，因此恰好名为
// "type" 的属性不受影响。
func geminiOpenAPISchema(raw json.RawMessage) (json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var schema any
	if err := decoder.Decode(&schema); err != nil {
		return nil, errors.New("must be a JSON object")
	}
	if _, ok := schema.(map[string]any); !ok {
		return nil, errors.New("must be a JSON object")
	}
	return json.Marshal(geminiSchemaNode(schema))
}

func geminiSchemaNode(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := make(map[string]any, len(m))
	for k, val := range m {
		switch k {
		case "type":
			if s, ok := val.(string); ok {
				val = strings.ToLower(s)
			}
		case "items", "additionalProperties", "not":
			val = geminiSchemaNode(val)
		case "anyOf", "oneOf", "allOf", "prefixItems":
			if list, ok := val.([]any); ok {
				for i := range list {
					list[i] = geminiSchemaNode(list[i])
				}
			}
		case "properties", "$defs", "definitions", "patternProperties":
			if props, ok := val.(map[string]any); ok {
				for name, prop := range props {
					props[name] = geminiSchemaNode(prop)
				}
			}
		}
		out[k] = val
	}
	return out
}

// applyTo maps functionCallingConfig onto the canonical tool choice: AUTO and
// VALIDATED (calls are checked against their schema, which the backends do
// anyway) become "auto", NONE "none", ANY "required" — or, with exactly one
// allowed function, that function by name. ANY with several allowed functions
// narrows the tool list to them.
//
// applyTo 把 functionCallingConfig 映射到 canonical 工具选择：AUTO 与 VALIDATED（调用
// 按 schema 校验，后端本来就会做）为 "auto"，NONE 为 "none"，ANY 为 "required"——只允许
// 一个函数时则按名字指定它。ANY 允许多个函数时，工具列表收窄到这些函数。
func (c *geminiToolConfig) applyTo(chat *runtime.ChatRequest) error {
	if c == nil || c.FunctionCallingConfig == nil {
		return nil
	}
	cfg := c.FunctionCallingConfig
	switch strings.ToUpper(cfg.Mode) {
	case "", "MODE_UNSPECIFIED":
	case "AUTO", "VALIDATED":
		chat.ToolChoice = "auto"
	case "NONE":
		chat.ToolChoice = "none"
	case "ANY":
		allowed := cfg.AllowedFunctionNames
		if len(allowed) == 1 {
			encoded, err := json.Marshal(map[string]any{"type": "function", "function": map[string]string{"name": allowed[0]}})
			if err != nil {
				return err
			}
			chat.ToolChoice = string(encoded)
			return nil
		}
		chat.ToolChoice = "required"
		if len(allowed) > 1 {
			keep := make(map[string]bool, len(allowed))
			for _, name := range allowed {
				keep[name] = true
			}
			var tools []runtime.Tool
			for _, t := range chat.Tools {
				if keep[t.Function.Name] {
					tools = append(tools, t)
				}
			}
			chat.Tools = tools
		}
	default:
		return fmt.Errorf("toolConfig.functionCallingConfig.mode %q is not supported", cfg.Mode)
	}
	return nil
}

// geminiCallLedger pairs function calls with their responses across the
// conversation. Gemini names a call by function name and gives it an id only
// optionally; the canonical request needs an id on both sides, so a call
// without one gets a synthesized id, and a response without one takes the
// oldest unanswered call to the same function.
//
// geminiCallLedger 在整段对话中把函数调用与其结果配对。Gemini 按函数名指称调用，id 可有
// 可无；canonical 请求两侧都需要 id，因此没有 id 的调用会得到一个合成 id，没有 id 的结果
// 取同名函数中最早尚未被回答的那次调用。
type geminiCallLedger struct {
	seq     int
	pending []runtime.ToolCall
}

func (l *geminiCallLedger) call(fc *geminiFunctionCall) (runtime.ToolCall, error) {
	if fc.Name == "" {
		return runtime.ToolCall{}, errors.New(`a functionCall part requires "name"`)
	}
	id := fc.ID
	if id == "" {
		l.seq++
		id = "call_gemini_" + strconv.Itoa(l.seq)
	}
	args := string(fc.Args)
	if args == "" || args == "null" {
		args = "{}"
	}
	call := runtime.ToolCall{ID: id, Type: "function", Function: runtime.FunctionCall{Name: fc.Name, Arguments: args}}
	l.pending = append(l.pending, call)
	return call, nil
}

func (l *geminiCallLedger) answer(fr *geminiFunctionResponse) (string, error) {
	for i, c := range l.pending {
		if (fr.ID != "" && c.ID == fr.ID) || (fr.ID == "" && c.Function.Name == fr.Name) {
			l.pending = append(l.pending[:i], l.pending[i+1:]...)
			return c.ID, nil
		}
	}
	if fr.ID != "" {
		return fr.ID, nil
	}
	return "", fmt.Errorf("functionResponse %q does not answer any earlier functionCall", fr.Name)
}

// content converts one Gemini content into canonical messages. A "model" turn
// is one assistant message (its thought parts are a prior turn's reasoning
// and are not replayed). Any other turn is user input, where each
// functionResponse part becomes its own "tool" message, as anthropic.go does
// for tool_result blocks, and the parts between them are user messages.
//
// content 把一个 Gemini content 转成 canonical 消息。"model" 回合是一条 assistant 消息
// （其中的 thought 片段是上一轮的思考，不回放）。其他回合都是用户输入：每个
// functionResponse 片段各自成为一条 "tool" 消息（与 anthropic.go 处理 tool_result 块
// 相同），它们之间的片段成为 user 消息。
func (l *geminiCallLedger) content(c geminiContent) ([]runtime.ChatMessage, error) {
	role := "user"
	switch c.Role {
	case "", "user", "function", "tool":
	case "model", "assistant":
		role = "assistant"
	default:
		return nil, fmt.Errorf(`role must be "user" or "model", got %q`, c.Role)
	}

	var out []runtime.ChatMessage
	var run []geminiPart
	var calls []runtime.ToolCall
	flush := func() error {
		text, parts, err := geminiContentRun(run)
		if err != nil {
			return err
		}
		if text != "" || len(parts) > 0 || len(calls) > 0 {
			out = append(out, runtime.ChatMessage{Role: role, Content: text, ContentParts: parts, ToolCalls: calls})
		}
		run, calls = nil, nil
		return nil
	}
	for j, p := range c.Parts {
		switch {
		case len(p.ExecutableCode) > 0 || len(p.CodeExecutionResult) > 0:
			return nil, fmt.Errorf("parts[%d]: code execution parts are not supported by this Gemini-compatible endpoint", j)
		case p.Thought:
			continue
		case p.FunctionCall != nil:
			if role != "assistant" {
				return nil, fmt.Errorf(`parts[%d]: a functionCall part belongs to a "model" turn`, j)
			}
			call, err := l.call(p.FunctionCall)
			if err != nil {
				return nil, fmt.Errorf("parts[%d]: %w", j, err)
			}
			calls = append(calls, call)
		case p.FunctionResponse != nil:
			if role == "assistant" {
				return nil, fmt.Errorf(`parts[%d]: a functionResponse part belongs to a "user" turn`, j)
			}
			if len(p.FunctionResponse.Parts) > 0 && string(p.FunctionResponse.Parts) != "[]" {
				return nil, fmt.Errorf("parts[%d]: functionResponse.parts is not supported by this Gemini-compatible endpoint", j)
			}
			if err := flush(); err != nil {
				return nil, fmt.Errorf("parts[%d]: %w", j, err)
			}
			id, err := l.answer(p.FunctionResponse)
			if err != nil {
				return nil, fmt.Errorf("parts[%d]: %w", j, err)
			}
			out = append(out, runtime.ChatMessage{Role: "tool", Name: p.FunctionResponse.Name, ToolCallID: id, Content: geminiFunctionResult(p.FunctionResponse.Response)})
		case p.Text != nil || p.InlineData != nil || p.FileData != nil:
			run = append(run, p)
		case p.ThoughtSignature != "" || len(p.VideoMetadata) > 0:
			// A signature-only part carries nothing a non-Gemini backend can use.
			// 只带签名的片段没有非 Gemini 后端能用的内容。
			continue
		default:
			return nil, fmt.Errorf("parts[%d] has no data this Gemini-compatible endpoint supports", j)
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return out, nil
}

// geminiFunctionResult renders a functionResponse's "response" object as the
// tool message's text. Gemini CLI wraps a plain result as {"output": "…"} (and
// errors as {"error": "…"}); a lone string field like that is unwrapped, and
// anything else is passed as its JSON text.
//
// geminiFunctionResult 把 functionResponse 的 "response" 对象渲染为 tool 消息的文本。
// Gemini CLI 把普通结果包成 {"output": "…"}（错误包成 {"error": "…"}）；这种只有一个
// 字符串字段的对象会被拆开，其他情况按其 JSON 文本传递。
func geminiFunctionResult(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var single map[string]json.RawMessage
	if json.Unmarshal(raw, &single) == nil && len(single) == 1 {
		for key, value := range single {
			var s string
			if (key == "output" || key == "result" || key == "content") && json.Unmarshal(value, &s) == nil {
				return s
			}
		}
	}
	return string(raw)
}

// geminiContentRun converts a run of text, inlineData and fileData parts into
// one message's content: plain text when the run is text only, otherwise one
// ContentPart per part, in order — the same two modes anthropicContentRun uses.
//
// geminiContentRun 把一段文本、inlineData 与 fileData 片段转成一条消息的内容：只有文本
// 时为纯文本，否则按顺序每个片段一个 ContentPart——与 anthropicContentRun 的两种模式相同。
func geminiContentRun(run []geminiPart) (string, []runtime.ContentPart, error) {
	multimodal := false
	for _, p := range run {
		if p.Text == nil {
			multimodal = true
			break
		}
	}
	if !multimodal {
		var sb strings.Builder
		for _, p := range run {
			sb.WriteString(*p.Text)
		}
		return sb.String(), nil, nil
	}
	parts := make([]runtime.ContentPart, 0, len(run))
	for _, p := range run {
		switch {
		case p.Text != nil:
			parts = append(parts, runtime.ContentPart{Type: "text", Text: *p.Text})
		case p.InlineData != nil:
			part, err := geminiInlinePart(p.InlineData)
			if err != nil {
				return "", nil, err
			}
			parts = append(parts, part)
		case p.FileData != nil:
			if p.FileData.FileURI == "" {
				return "", nil, errors.New(`a fileData part requires "fileUri"`)
			}
			if strings.HasPrefix(strings.ToLower(p.FileData.MimeType), "image/") {
				parts = append(parts, runtime.ContentPart{Type: "image_url", ImageURL: &runtime.ContentImageURL{URL: p.FileData.FileURI}})
			} else {
				parts = append(parts, runtime.ContentPart{Type: "file", File: &runtime.ContentFile{URL: p.FileData.FileURI, Filename: p.FileData.DisplayName}})
			}
		}
	}
	return "", parts, nil
}

// geminiInlinePart maps inline bytes by MIME type: images to image_url and
// audio to input_audio, as the other front doors carry them, and anything else
// (PDF, plain text, …) to a file part, all as data: URIs.
//
// geminiInlinePart 按 MIME 类型映射内联字节：图片映射为 image_url、音频映射为
// input_audio（与其他前门的承载方式相同），其他（PDF、纯文本……）映射为 file 片段，
// 都以 data: URI 表示。
func geminiInlinePart(b *geminiBlob) (runtime.ContentPart, error) {
	if b.MimeType == "" || b.Data == "" {
		return runtime.ContentPart{}, errors.New(`an inlineData part requires "mimeType" and "data"`)
	}
	mime := strings.ToLower(b.MimeType)
	switch {
	case strings.HasPrefix(mime, "image/"):
		return runtime.ContentPart{Type: "image_url", ImageURL: &runtime.ContentImageURL{URL: "data:" + b.MimeType + ";base64," + b.Data}}, nil
	case strings.HasPrefix(mime, "audio/"):
		format := strings.TrimPrefix(mime, "audio/")
		switch format {
		case "mpeg", "mpeg3", "x-mpeg-3":
			format = "mp3"
		case "x-wav", "wave", "vnd.wave":
			format = "wav"
		}
		return runtime.ContentPart{Type: "input_audio", Audio: &runtime.ContentAudio{Data: b.Data, Format: format}}, nil
	}
	return runtime.ContentPart{Type: "file", File: &runtime.ContentFile{URL: "data:" + b.MimeType + ";base64," + b.Data, Filename: b.DisplayName}}, nil
}

// geminiModelName applies the context-window marker and thinking suffix the
// other front doors accept on a model name (see prepareRequest), returning the
// model to route and the reasoning a suffix asks for, if any.
//
// geminiModelName 应用其他前门在模型名上接受的上下文窗口标记与思考后缀（见
// prepareRequest），返回用于路由的模型以及后缀所要求的思考设置（如果有）。
func geminiModelName(model string) (string, *runtime.ReasoningConfig) {
	model = strings.TrimPrefix(model, "models/")
	model, _ = stripContextWindowSuffix(model)
	base, reasoning, ok := parseModelSuffix(model)
	if !ok {
		return model, nil
	}
	return base, &reasoning
}

// -----------------------------------------------------------------------
// Response wire types
// -----------------------------------------------------------------------

type geminiResponse struct {
	Candidates    []geminiCandidate `json:"candidates"`
	UsageMetadata *geminiUsage      `json:"usageMetadata,omitempty"`
	ModelVersion  string            `json:"modelVersion,omitempty"`
	ResponseID    string            `json:"responseId,omitempty"`
}

type geminiCandidate struct {
	Content      geminiContent `json:"content"`
	FinishReason string        `json:"finishReason,omitempty"`
	Index        int           `json:"index"`
}

type geminiUsage struct {
	PromptTokenCount     int `json:"promptTokenCount"`
	CandidatesTokenCount int `json:"candidatesTokenCount"`
	TotalTokenCount      int `json:"totalTokenCount"`
	ThoughtsTokenCount   int `json:"thoughtsTokenCount,omitempty"`
}

// geminiUsageFrom restates a canonical usage in Gemini's terms, where
// candidate tokens exclude the thinking that OpenAI-shaped completion tokens
// include.
// geminiUsageFrom 把 canonical 用量换成 Gemini 的口径：候选 token 不含思考，而 OpenAI
// 形状的 completion token 包含思考。
func geminiUsageFrom(u runtime.Usage) *geminiUsage {
	thoughts := min(max(u.ReasoningTokens, 0), u.CompletionTokens)
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	return &geminiUsage{
		PromptTokenCount:     u.PromptTokens,
		CandidatesTokenCount: u.CompletionTokens - thoughts,
		TotalTokenCount:      total,
		ThoughtsTokenCount:   thoughts,
	}
}

// geminiFinishReason maps this Gateway's finish reason onto Gemini's. A
// function call ends with STOP on Gemini, so "tool_calls" does too.
// geminiFinishReason 把本 Gateway 的结束原因映射为 Gemini 的取值。Gemini 上函数调用以
// STOP 结束，因此 "tool_calls" 同样如此。
func geminiFinishReason(reason string) string {
	switch reason {
	case "length":
		return "MAX_TOKENS"
	case "content_filter":
		return "SAFETY"
	}
	return "STOP"
}

func geminiText(s string) geminiPart { return geminiPart{Text: &s} }

// geminiCallPart renders one tool call as a functionCall part. Arguments that
// are not a JSON object (a backend that streamed broken JSON) are sent as an
// empty object, since Gemini's args must be one.
// geminiCallPart 把一次工具调用渲染为 functionCall 片段。不是 JSON 对象的参数（后端流出了
// 损坏的 JSON）以空对象发送，因为 Gemini 的 args 必须是对象。
func geminiCallPart(c runtime.ToolCall) geminiPart {
	args := json.RawMessage(strings.TrimSpace(c.Function.Arguments))
	var object map[string]json.RawMessage
	if json.Unmarshal(args, &object) != nil || object == nil {
		args = json.RawMessage("{}")
	}
	return geminiPart{FunctionCall: &geminiFunctionCall{ID: c.ID, Name: c.Function.Name, Args: args}}
}

// geminiResponseParts renders a response message: reasoning as a thought part
// when the caller asked for thoughts, then text, then one functionCall part
// per tool call. A message with none of them still gets an empty text part.
// geminiResponseParts 渲染一条响应消息：调用方要求思考时先是 thought 片段，然后是文本，
// 再按每次工具调用一个 functionCall 片段。什么都没有的消息仍得到一个空文本片段。
func geminiResponseParts(msg runtime.ChatMessage, includeThoughts bool) []geminiPart {
	var parts []geminiPart
	if includeThoughts && msg.ReasoningContent != "" {
		thought := geminiText(msg.ReasoningContent)
		thought.Thought = true
		parts = append(parts, thought)
	}
	if msg.Content != "" {
		parts = append(parts, geminiText(msg.Content))
	}
	for _, c := range msg.ToolCalls {
		parts = append(parts, geminiCallPart(c))
	}
	if msg.Content == "" && len(msg.ToolCalls) == 0 {
		parts = append(parts, geminiText(""))
	}
	return parts
}

// -----------------------------------------------------------------------
// Handlers
// -----------------------------------------------------------------------

// geminiModelAction serves POST /v1beta/models/{target...}, dispatching on
// the action after the model name.
// geminiModelAction 服务 POST /v1beta/models/{target...}，按模型名之后的动作分派。
func (h *handlers) geminiModelAction(w http.ResponseWriter, r *http.Request) {
	model, action, ok := geminiTarget(r.PathValue("target"))
	if !ok {
		writeGeminiError(w, http.StatusNotFound, "the path must name a model and an action, as models/{model}:{action}")
		return
	}
	switch action {
	case geminiActionGenerate:
		h.geminiGenerate(w, r, model, false)
	case geminiActionStream:
		h.geminiGenerate(w, r, model, true)
	case geminiActionEmbed:
		h.geminiEmbed(w, r, model, false)
	case geminiActionBatchEmbed:
		h.geminiEmbed(w, r, model, true)
	case geminiActionCountTokens:
		noteRequestModel(r.Context(), model)
		writeGeminiError(w, http.StatusNotImplemented, "countTokens is not supported: this gateway has no tokenizer for the models it routes to")
	default:
		writeGeminiError(w, http.StatusNotFound, fmt.Sprintf("action %q is not supported by this Gemini-compatible endpoint", action))
	}
}

func (h *handlers) geminiGenerate(w http.ResponseWriter, r *http.Request, rawModel string, stream bool) {
	start := time.Now()
	noteRequestModel(r.Context(), rawModel)
	r = r.WithContext(scheduler.WithSessionKey(r.Context(), sessionKey(r, requestProbe{}))) // headers only / 只看请求头
	var req geminiGenerateRequest
	if err := decodeGeminiBody(w, r, &req); err != nil {
		writeGeminiDecodeError(w, r, err)
		return
	}
	model, suffix := geminiModelName(rawModel)
	if model == "" {
		writeGeminiError(w, http.StatusBadRequest, "the path must name a model")
		return
	}
	conv, err := req.toRuntime(model)
	if err != nil {
		writeGeminiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.denied(r, conv.chat.Messages) {
		writeGeminiError(w, http.StatusForbidden, moderationMessage)
		return
	}
	if suffix != nil {
		conv.chat.Reasoning = suffix
	}
	if stream {
		observed := h.observeInferenceStream(w, r, EndpointGeminiGenerate, model, start)
		defer observed.finish()
		w = observed
	}
	if err := h.awaitConversationModel(r.Context(), model, stream); err != nil {
		handleGeminiDispatchError(w, h.logger, err)
		return
	}
	if h.useNativeGemini(r.Context(), conv.chat) {
		h.nativeGemini(w, r, conv, stream, start)
		return
	}
	if stream {
		h.geminiGenerateStream(w, r, conv, start)
		return
	}
	h.geminiGenerateOnce(w, r, conv, start)
}

func (h *handlers) geminiGenerateOnce(w http.ResponseWriter, r *http.Request, conv geminiConversion, start time.Time) {
	canonical := conv.chat
	resp, candidate, err := h.sched.Chat(r.Context(), canonical)
	if err != nil {
		handleGeminiDispatchError(w, h.logger, err)
		return
	}
	if canonical.MaxTokens != nil {
		writeChatLimitWarning(w, candidate, canonical, "generationConfig.maxOutputTokens")
	}
	modelVersion := resp.Model
	if modelVersion == "" {
		modelVersion = canonical.Model
	}
	body := geminiResponse{
		Candidates: []geminiCandidate{{
			Content:      geminiContent{Role: "model", Parts: geminiResponseParts(resp.Message, conv.includeThoughts)},
			FinishReason: geminiFinishReason(resp.FinishReason),
		}},
		UsageMetadata: geminiUsageFrom(resp.Usage),
		ModelVersion:  modelVersion,
		ResponseID:    resp.ID,
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
	h.logTTFT(r, canonical.Model, candidate.NodeID, start, false)
	h.recordUsageOn(r.Context(), candidate.NodeID, resp.Usage, time.Since(start), UsageEndpointGeminiGenerate, canonical.Model)
}

// geminiStreamWriter frames streamed responses the two ways Gemini does:
// server-sent events for ?alt=sse (what the genai SDKs ask for), otherwise
// one JSON array whose elements arrive as they are produced.
//
// geminiStreamWriter 以 Gemini 的两种方式给流式响应分帧：?alt=sse 时为 SSE（genai SDK
// 使用的方式），否则是一个 JSON 数组，其元素随产出逐个到达。
type geminiStreamWriter struct {
	w     io.Writer
	sse   bool
	wrote bool
}

func (s *geminiStreamWriter) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var frame []byte
	switch {
	case s.sse:
		frame = append(append([]byte("data: "), b...), "\r\n\r\n"...)
	case !s.wrote:
		frame = append([]byte("["), b...)
	default:
		frame = append([]byte(",\r\n"), b...)
	}
	s.wrote = true
	_, err = s.w.Write(frame)
	return err
}

func (s *geminiStreamWriter) close() {
	if s.sse {
		return
	}
	if !s.wrote {
		_, _ = s.w.Write([]byte("["))
	}
	_, _ = s.w.Write([]byte("]"))
}

// geminiGenerateStream serves streamGenerateContent. Text and thought
// fragments are sent as they arrive. Function calls are held until the end:
// Gemini sends each call whole, with its arguments as an object, while the
// backends stream argument fragments — the one place this front door has to
// wait for the stream before writing. The last chunk carries those calls, the
// finish reason and the usage.
//
// geminiGenerateStream 服务 streamGenerateContent。文本与思考片段随到随发。函数调用留到
// 最后：Gemini 整个发送每次调用、参数为对象，而后端流出的是参数片段——这是本前门唯一需要
// 等流结束才能写出的地方。最后一块携带这些调用、结束原因与用量。
func (h *handlers) geminiGenerateStream(w http.ResponseWriter, r *http.Request, conv geminiConversion, start time.Time) {
	canonical := conv.chat
	stream, candidate, err := h.sched.ChatStream(r.Context(), canonical)
	if err != nil {
		handleGeminiDispatchError(w, h.logger, err)
		return
	}
	defer stream.Close()
	if canonical.MaxTokens != nil {
		writeChatLimitWarning(w, candidate, canonical, "generationConfig.maxOutputTokens")
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeGeminiError(w, http.StatusInternalServerError, "this connection does not support streaming")
		return
	}
	out := &geminiStreamWriter{w: w, sse: r.URL.Query().Get("alt") == "sse"}
	if out.sse {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(http.StatusOK)

	responseID := "resp_" + newRequestID()
	chunk := func(parts []geminiPart, finish string, usage *geminiUsage) geminiResponse {
		return geminiResponse{
			Candidates:    []geminiCandidate{{Content: geminiContent{Role: "model", Parts: parts}, FinishReason: finish}},
			UsageMetadata: usage,
			ModelVersion:  canonical.Model,
			ResponseID:    responseID,
		}
	}

	var calls []runtime.ToolCall
	callAt := map[int]int{} // ToolCallDelta.Index -> calls index / 工具调用下标 -> calls 下标
	finish := ""
	var usage runtime.Usage
	loggedTTFT := false
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			var parts []geminiPart
			for _, c := range calls {
				parts = append(parts, geminiCallPart(c))
			}
			if len(parts) == 0 {
				parts = []geminiPart{geminiText("")}
			}
			writeErr := out.write(chunk(parts, geminiFinishReason(finish), geminiUsageFrom(usage)))
			out.close()
			flusher.Flush()
			if writeErr == nil && len(calls) != 0 {
				observedStream(w).content()
			}
			observedStream(w).end(streamCompleted)
			h.recordUsageOn(r.Context(), candidate.NodeID, usage, time.Since(start), UsageEndpointGeminiGenerate, canonical.Model)
			return
		}
		if err != nil {
			observedStream(w).fail(err)
			// The status line is already written, so the failure becomes one
			// more element of the stream, as chat.go's chatStream reports it.
			// 状态行已经写出，因此失败作为流中的又一个元素报告，与 chat.go 的 chatStream 一致。
			status, msg := 500, "the stream ended with an error"
			if runtime.IsManagedCLI(candidate.Kind) {
				status, _, _, msg = h.cliStreamFailure(w, r, candidate, err)
			} else {
				h.logger.Error("gemini stream failed", slog.Any("error", err), slog.String("node_id", candidate.NodeID))
			}
			_ = out.write(geminiErrorBody{Error: geminiErrorJSON{Code: status, Message: msg, Status: geminiStatus(status)}})
			out.close()
			flusher.Flush()
			return
		}
		if ev.Usage != nil {
			usage = *ev.Usage
		}
		if ev.FinishReason != "" {
			finish = ev.FinishReason
		}
		for _, td := range ev.Delta.ToolCalls {
			i, seen := callAt[td.Index]
			if !seen {
				i = len(calls)
				callAt[td.Index] = i
				calls = append(calls, runtime.ToolCall{Type: "function"})
			}
			if td.ID != "" {
				calls[i].ID = td.ID
			}
			if calls[i].Function.Name == "" {
				calls[i].Function.Name = td.Function.Name
			}
			calls[i].Function.Arguments += td.Function.Arguments
		}
		var parts []geminiPart
		if conv.includeThoughts && ev.Delta.ReasoningContent != "" {
			thought := geminiText(ev.Delta.ReasoningContent)
			thought.Thought = true
			parts = append(parts, thought)
		}
		if ev.Delta.Content != "" {
			parts = append(parts, geminiText(ev.Delta.Content))
		}
		if len(parts) == 0 {
			continue
		}
		if err := out.write(chunk(parts, "", nil)); err != nil {
			return
		}
		flusher.Flush()
		observedStream(w).content()
		if !loggedTTFT {
			loggedTTFT = true
			h.logTTFT(r, canonical.Model, candidate.NodeID, start, true)
			h.metrics.TTFT(EndpointGeminiGenerate, time.Since(start))
		}
	}
}

// -----------------------------------------------------------------------
// Embeddings
// -----------------------------------------------------------------------

type geminiEmbedRequest struct {
	Model                string         `json:"model,omitempty"`
	Content              *geminiContent `json:"content"`
	OutputDimensionality *int           `json:"outputDimensionality,omitempty"`
	// TaskType and Title steer Google's own embedding models and are ignored.
	// TaskType 与 Title 用于调节 Google 自己的嵌入模型，被忽略。
}

type geminiEmbedding struct {
	Values []float32 `json:"values"`
}

// text reduces the request's content to the one string an embedding takes.
// text 把请求内容归约为嵌入所需的单个字符串。
func (e geminiEmbedRequest) text() (string, error) {
	if e.Content == nil {
		return "", errors.New(`"content" is required`)
	}
	var sb strings.Builder
	for i, p := range e.Content.Parts {
		if p.Text == nil {
			return "", fmt.Errorf("content.parts[%d]: only text parts can be embedded", i)
		}
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(*p.Text)
	}
	if sb.Len() == 0 {
		return "", errors.New("content must contain text")
	}
	return sb.String(), nil
}

// geminiEmbed serves embedContent and batchEmbedContents with one embedding
// call. A batch must name the path's model (or none) and one dimensionality,
// because it becomes a single canonical request.
//
// geminiEmbed 用一次嵌入调用服务 embedContent 与 batchEmbedContents。批量请求必须使用
// 路径中的模型（或不写）以及同一个维度，因为它会变成一个 canonical 请求。
func (h *handlers) geminiEmbed(w http.ResponseWriter, r *http.Request, rawModel string, batch bool) {
	start := time.Now()
	noteRequestModel(r.Context(), rawModel)
	model := strings.TrimPrefix(rawModel, "models/")
	var requests []geminiEmbedRequest
	if batch {
		var body struct {
			Requests []geminiEmbedRequest `json:"requests"`
		}
		if err := decodeGeminiBody(w, r, &body); err != nil {
			writeGeminiDecodeError(w, r, err)
			return
		}
		requests = body.Requests
	} else {
		var body geminiEmbedRequest
		if err := decodeGeminiBody(w, r, &body); err != nil {
			writeGeminiDecodeError(w, r, err)
			return
		}
		requests = []geminiEmbedRequest{body}
	}
	if len(requests) == 0 {
		writeGeminiError(w, http.StatusBadRequest, "requests must not be empty")
		return
	}
	canonical := runtime.EmbeddingRequest{Model: model, Input: make([]string, len(requests))}
	for i, e := range requests {
		if e.Model != "" && strings.TrimPrefix(e.Model, "models/") != model {
			writeGeminiError(w, http.StatusBadRequest, fmt.Sprintf("requests[%d].model must match the model in the path", i))
			return
		}
		if i == 0 {
			canonical.Dimensions = e.OutputDimensionality
		} else if (e.OutputDimensionality == nil) != (canonical.Dimensions == nil) ||
			(e.OutputDimensionality != nil && *e.OutputDimensionality != *canonical.Dimensions) {
			writeGeminiError(w, http.StatusBadRequest, "every request in a batch must ask for the same outputDimensionality")
			return
		}
		text, err := e.text()
		if err != nil {
			writeGeminiError(w, http.StatusBadRequest, err.Error())
			return
		}
		canonical.Input[i] = text
	}

	resp, candidate, err := h.sched.Embed(r.Context(), canonical)
	if err != nil {
		handleGeminiDispatchError(w, h.logger, err)
		return
	}
	vectors := make([]geminiEmbedding, len(canonical.Input))
	for i, e := range resp.Data {
		if e.Index >= 0 && e.Index < len(vectors) {
			vectors[e.Index] = geminiEmbedding{Values: e.Vector}
		} else if i < len(vectors) {
			vectors[i] = geminiEmbedding{Values: e.Vector}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if batch {
		_ = json.NewEncoder(w).Encode(struct {
			Embeddings []geminiEmbedding `json:"embeddings"`
		}{vectors})
	} else {
		_ = json.NewEncoder(w).Encode(struct {
			Embedding geminiEmbedding `json:"embedding"`
		}{vectors[0]})
	}
	h.recordUsageOn(r.Context(), candidate.NodeID, resp.Usage, time.Since(start), UsageEndpointGeminiEmbed, model)
}

// -----------------------------------------------------------------------
// Model list
// -----------------------------------------------------------------------

type geminiModelJSON struct {
	Name                       string   `json:"name"`
	BaseModelID                string   `json:"baseModelId"`
	Version                    string   `json:"version"`
	DisplayName                string   `json:"displayName"`
	Description                string   `json:"description"`
	SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
}

func geminiModelFrom(m scheduler.ModelInfo) geminiModelJSON {
	name := m.DisplayName
	if name == "" {
		name = m.ID
	}
	return geminiModelJSON{
		Name:                       "models/" + m.ID,
		BaseModelID:                m.ID,
		Version:                    "001",
		DisplayName:                name,
		Description:                "",
		SupportedGenerationMethods: []string{geminiActionGenerate, geminiActionStream},
	}
}

// geminiModels serves GET /v1beta/models from the same catalogue as GET
// /v1/models, in one page.
// geminiModels 以与 GET /v1/models 相同的目录服务 GET /v1beta/models，只有一页。
func (h *handlers) geminiModels(w http.ResponseWriter, r *http.Request) {
	models := h.sched.Models(r.Context())
	out := make([]geminiModelJSON, len(models))
	for i, m := range models {
		out[i] = geminiModelFrom(m)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		Models []geminiModelJSON `json:"models"`
	}{out})
}

// geminiModel serves GET /v1beta/models/{name...}.
// geminiModel 服务 GET /v1beta/models/{name...}。
func (h *handlers) geminiModel(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.PathValue("name"), "models/")
	for _, m := range h.sched.Models(r.Context()) {
		if m.ID == id {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(geminiModelFrom(m))
			return
		}
	}
	writeGeminiError(w, http.StatusNotFound, "the requested model is not available on any connected node")
}
