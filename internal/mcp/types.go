// Package mcp implements the Model Context Protocol (MCP) server for kspcam.
// It supports Stdio, legacy HTTP/SSE (2024-11-05), and Streamable HTTP
// (2025-03-26) transports over JSON-RPC 2.0.
package mcp

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Standard JSON-RPC 2.0 and MCP protocol versions and error codes.
const (
	JSONRPCVersion          = "2.0"
	ProtocolVersionLatest   = "2025-03-26"
	ProtocolVersion20250326 = "2025-03-26"
	ProtocolVersion20241105 = "2024-11-05"
	ProtocolVersion         = ProtocolVersion20241105
	ProtocolVersionOld      = "2024-10-07"

	// HTTP transport header names defined by MCP 2025-03-26 Streamable HTTP.
	HeaderSessionID       = "Mcp-Session-Id"
	HeaderProtocolVersion = "MCP-Protocol-Version"

	CodeParseError        = -32700
	CodeInvalidRequest    = -32600
	CodeMethodNotFound    = -32601
	CodeInvalidParams     = -32602
	CodeInternalError     = -32603
	CodeUnauthorized      = -32001
	CodeDeviceUnreachable = -32002
)

// SupportedProtocolVersions returns the MCP protocol versions supported by this server,
// ordered newest first.
func SupportedProtocolVersions() []string {
	return []string{ProtocolVersion20250326, ProtocolVersion20241105}
}

// NegotiateProtocolVersion picks the mutually supported MCP protocol version
// for an initialize request. Both "2025-03-26" and "2024-11-05" are explicitly
// supported; unknown or empty client versions negotiate to the latest supported
// protocol version ("2025-03-26") per the MCP lifecycle specification.
func NegotiateProtocolVersion(requested string) string {
	switch strings.TrimSpace(requested) {
	case ProtocolVersion20250326:
		return ProtocolVersion20250326
	case ProtocolVersion20241105, ProtocolVersionOld:
		return ProtocolVersion20241105
	default:
		return ProtocolVersionLatest
	}
}

// JSONRPCRequest represents an incoming JSON-RPC 2.0 request.
type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// JSONRPCResponse represents an outgoing JSON-RPC 2.0 response.
type JSONRPCResponse struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      any           `json:"id"`
	Result  any           `json:"result,omitempty"`
	Error   *JSONRPCError `json:"error,omitempty"`
}

// JSONRPCNotification represents a notification message without an ID.
type JSONRPCNotification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// JSONRPCError defines standard and application-specific error structures.
type JSONRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *JSONRPCError) Error() string {
	return fmt.Sprintf("jsonrpc error [%d]: %s", e.Code, e.Message)
}

// NewJSONRPCError creates a formatted JSONRPCError.
func NewJSONRPCError(code int, message string, data any) *JSONRPCError {
	return &JSONRPCError{
		Code:    code,
		Message: message,
		Data:    data,
	}
}

// ClientInfo describes the connecting MCP client.
type ClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// InitializeParams holds parameters for the "initialize" handshake.
type InitializeParams struct {
	ProtocolVersion string          `json:"protocolVersion"`
	Capabilities    json.RawMessage `json:"capabilities,omitempty"`
	ClientInfo      *ClientInfo     `json:"clientInfo,omitempty"`
}

// ServerInfo identifies the MCP server.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ToolsCapability indicates server tool support.
type ToolsCapability struct {
	ListChanged bool `json:"listChanged"`
}

// ResourcesCapability indicates server resource support.
type ResourcesCapability struct {
	Subscribe   bool `json:"subscribe,omitempty"`
	ListChanged bool `json:"listChanged"`
}

// PromptsCapability indicates server prompt template support.
type PromptsCapability struct {
	ListChanged bool `json:"listChanged"`
}

// ServerCapabilities defines features offered by the MCP server.
type ServerCapabilities struct {
	Tools     *ToolsCapability     `json:"tools,omitempty"`
	Resources *ResourcesCapability `json:"resources,omitempty"`
	Prompts   *PromptsCapability   `json:"prompts,omitempty"`
}

// InitializeResult is returned in response to "initialize".
type InitializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    ServerCapabilities `json:"capabilities"`
	ServerInfo      ServerInfo         `json:"serverInfo"`
}

// ToolInputSchema describes the JSON Schema for tool parameters.
type ToolInputSchema struct {
	Type        string         `json:"type"`
	Properties  map[string]any `json:"properties,omitempty"`
	Required    []string       `json:"required,omitempty"`
	Description string         `json:"description,omitempty"`
}

// Tool defines an invokable MCP tool.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema ToolInputSchema `json:"inputSchema"`
}

// ToolsListResult is returned by "tools/list".
type ToolsListResult struct {
	Tools []Tool `json:"tools"`
}

// ToolCallParams describes arguments for "tools/call".
type ToolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// ContentItem represents a single content element (text or image) in a ToolResult or PromptMessage.
type ContentItem struct {
	Type     string `json:"type"` // "text" or "image"
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`     // base64 encoded for image
	MIMEType string `json:"mimeType,omitempty"` // e.g. "image/jpeg"
}

// ToolResult represents the output of a tool invocation.
type ToolResult struct {
	Content []ContentItem `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

// Resource defines a read-only MCP resource exposed via "resources/list".
type Resource struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mimeType,omitempty"`
}

// ResourcesListResult is returned by "resources/list".
type ResourcesListResult struct {
	Resources []Resource `json:"resources"`
}

// ResourceReadParams describes arguments for "resources/read".
type ResourceReadParams struct {
	URI string `json:"uri"`
}

// ResourceContent represents one payload returned by "resources/read".
type ResourceContent struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

// ResourceReadResult is returned by "resources/read".
type ResourceReadResult struct {
	Contents []ResourceContent `json:"contents"`
}

// PromptArgument describes one parameter for an MCP prompt template.
type PromptArgument struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// Prompt defines a reusable operational prompt exposed via "prompts/list".
type Prompt struct {
	Name        string           `json:"name"`
	Description string           `json:"description,omitempty"`
	Arguments   []PromptArgument `json:"arguments,omitempty"`
}

// PromptsListResult is returned by "prompts/list".
type PromptsListResult struct {
	Prompts []Prompt `json:"prompts"`
}

// PromptGetParams describes arguments for "prompts/get".
type PromptGetParams struct {
	Name      string            `json:"name"`
	Arguments map[string]string `json:"arguments,omitempty"`
}

// PromptMessage represents a single rendered message in a PromptGetResult.
type PromptMessage struct {
	Role    string      `json:"role"` // "user" or "assistant"
	Content ContentItem `json:"content"`
}

// PromptGetResult is returned by "prompts/get".
type PromptGetResult struct {
	Description string          `json:"description,omitempty"`
	Messages    []PromptMessage `json:"messages"`
}

// NewTextResult builds a successful ToolResult containing plain text.
func NewTextResult(text string) ToolResult {
	return ToolResult{
		Content: []ContentItem{
			{
				Type: "text",
				Text: text,
			},
		},
		IsError: false,
	}
}

// NewJSONResult serializes any value to pretty-printed JSON text inside a ToolResult.
func NewJSONResult(v any) (ToolResult, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ToolResult{}, fmt.Errorf("marshal tool result: %w", err)
	}
	return NewTextResult(string(b)), nil
}

// NewErrorResult builds an error ToolResult containing error message text.
func NewErrorResult(errMsg string) ToolResult {
	return ToolResult{
		Content: []ContentItem{
			{
				Type: "text",
				Text: errMsg,
			},
		},
		IsError: true,
	}
}

// NewImageResult builds an image ToolResult with base64 data and MIME type.
func NewImageResult(mimeType, base64Data string) ToolResult {
	return ToolResult{
		Content: []ContentItem{
			{
				Type:     "image",
				Data:     base64Data,
				MIMEType: mimeType,
			},
		},
		IsError: false,
	}
}
