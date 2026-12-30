// Package v1 defines the public mterm plugin protocol. Plugins may import
// this package, but must not import mterm/internal packages.
package v1

import "encoding/json"

const (
	Version           = "mterm.plugin/v1"
	UpdateVersion     = "mterm.plugin-update/v1"
	JSONRPCVersion    = "2.0"
	MaxFrameBytes     = 4 << 20
	MaxUIViewNodes    = 1000
	MaxUIViewDepth    = 24
	MaxUITextBytes    = 64 << 10
	MaxUpdateChunk    = 1 << 20
	MaxListItems      = 500
	PluginLogMaxBytes = 256 << 10
)

const (
	MethodInitialize   = "plugin.initialize"
	MethodInitialized  = "plugin.initialized"
	MethodHealth       = "plugin.health"
	MethodShutdown     = "plugin.shutdown"
	MethodUICall       = "plugin.ui.call"
	MethodCancel       = "plugin.cancel"
	MethodUpdateCheck  = "plugin.update/check"
	MethodUpdateFetch  = "plugin.update/fetch"
	MethodUpdateCancel = "plugin.update/cancel"
)

const (
	HostEventUI     = "host.ui.event"
	HostEventNotify = "host.notify"
	HostActionAsk   = "host.action.request"
)

const (
	HostErrorCodePermissionDenied   = -32003
	HostErrorReasonPermissionDenied = "permission_denied"
)

type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type RPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type RPCNotification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type InitializeParams struct {
	APIVersion      string          `json:"apiVersion"`
	HostVersion     string          `json:"hostVersion"`
	PluginID        string          `json:"pluginId"`
	PluginVersion   string          `json:"pluginVersion"`
	Target          string          `json:"target"`
	Locale          string          `json:"locale"`
	Permissions     []string        `json:"permissions"`
	Config          json.RawMessage `json:"config,omitempty"`
	Session         *SessionInfo    `json:"session,omitempty"`
	DeclaredEntries []Entry         `json:"declaredEntries,omitempty"`
	HostMethods     []string        `json:"hostMethods,omitempty"`
	ProtocolLimits  ProtocolLimits  `json:"protocolLimits"`
}

type ProtocolLimits struct {
	MaxFrameBytes  int `json:"maxFrameBytes"`
	MaxUIViewNodes int `json:"maxUIViewNodes"`
	MaxUITextBytes int `json:"maxUITextBytes"`
}

type InitializeResult struct {
	APIVersion    string   `json:"apiVersion"`
	PluginID      string   `json:"pluginId"`
	PluginVersion string   `json:"pluginVersion"`
	Capabilities  []string `json:"capabilities"`
	Entries       []Entry  `json:"entries"`
	Healthy       bool     `json:"healthy"`
	Health        string   `json:"health,omitempty"`
}

type SessionInfo struct {
	Key       string `json:"key,omitempty"`
	TabKey    string `json:"tabKey,omitempty"`
	PaneKey   string `json:"paneKey,omitempty"`
	Title     string `json:"title,omitempty"`
	HostID    string `json:"hostId,omitempty"`
	HostName  string `json:"hostName,omitempty"`
	Connected bool   `json:"connected,omitempty"`
	Remote    bool   `json:"remote,omitempty"`
}

type Entry struct {
	ID       string `json:"id"`
	Location string `json:"location"`
	Label    string `json:"label"`
	Icon     string `json:"icon,omitempty"`
	Surface  string `json:"surface"`
	Scope    string `json:"scope"`
	Priority int    `json:"priority,omitempty"`
}

type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Risk        string         `json:"risk"`
}

type Command struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Risk        string `json:"risk"`
}

type UIRequest struct {
	Action   string          `json:"action"`
	EntryID  string          `json:"entryId,omitempty"`
	ViewID   string          `json:"viewId,omitempty"`
	Value    json.RawMessage `json:"value,omitempty"`
	Session  *SessionInfo    `json:"session,omitempty"`
	Revision int64           `json:"revision,omitempty"`
}

type UIResponse struct {
	Revision  int64  `json:"revision"`
	Title     string `json:"title,omitempty"`
	View      View   `json:"view"`
	CloseOnOK bool   `json:"closeOnOk,omitempty"`
}

type View struct {
	Type        string          `json:"type"`
	ID          string          `json:"id,omitempty"`
	Text        string          `json:"text,omitempty"`
	Label       string          `json:"label,omitempty"`
	Description string          `json:"description,omitempty"`
	Placeholder string          `json:"placeholder,omitempty"`
	Hint        string          `json:"hint,omitempty"`
	Value       string          `json:"value,omitempty"`
	Number      *float64        `json:"number,omitempty"`
	ActionID    string          `json:"actionId,omitempty"`
	Method      string          `json:"method,omitempty"`
	MethodArgs  json.RawMessage `json:"methodArgs,omitempty"`
	Tone        string          `json:"tone,omitempty"`
	Language    string          `json:"language,omitempty"`
	Disabled    bool            `json:"disabled,omitempty"`
	Checked     bool            `json:"checked,omitempty"`
	Required    bool            `json:"required,omitempty"`
	Options     []Option        `json:"options,omitempty"`
	Items       []Item          `json:"items,omitempty"`
	Columns     []Column        `json:"columns,omitempty"`
	Rows        [][]string      `json:"rows,omitempty"`
	Progress    float64         `json:"progress,omitempty"`
	Total       float64         `json:"total,omitempty"`
	Values      []float64       `json:"values,omitempty"`
	Series      []Series        `json:"series,omitempty"`
	Tabs        []Tab           `json:"tabs,omitempty"`
	GridColumns int             `json:"gridColumns,omitempty"`
	Format      string          `json:"format,omitempty"`
	Children    []View          `json:"children,omitempty"`
	Min         *float64        `json:"min,omitempty"`
	Max         *float64        `json:"max,omitempty"`
	RefreshMs   int             `json:"refreshMs,omitempty"`
}

type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Series is one bounded line of a chart. Tone selects a semantic palette
// color; plugins never pass raw colors.
type Series struct {
	Label  string    `json:"label,omitempty"`
	Tone   string    `json:"tone,omitempty"`
	Values []float64 `json:"values,omitempty"`
}

// Tab is one entry of a horizontally scrollable tab bar. View.Value holds
// the active tab value. Tabs with an action emit it through the standard
// action event path.
type Tab struct {
	Value    string `json:"value"`
	Label    string `json:"label,omitempty"`
	Badge    string `json:"badge,omitempty"`
	Tone     string `json:"tone,omitempty"`
	ActionID string `json:"actionId,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

type Item struct {
	ID          string       `json:"id,omitempty"`
	Title       string       `json:"title,omitempty"`
	Subtitle    string       `json:"subtitle,omitempty"`
	Description string       `json:"description,omitempty"`
	Value       string       `json:"value,omitempty"`
	Badge       string       `json:"badge,omitempty"`
	Tone        string       `json:"tone,omitempty"`
	ActionID    string       `json:"actionId,omitempty"`
	Disabled    bool         `json:"disabled,omitempty"`
	Checked     bool         `json:"checked,omitempty"`
	Fields      []ItemField  `json:"fields,omitempty"`
	Actions     []ItemAction `json:"actions,omitempty"`
}

// ItemAction is one compact button in a list row's action column. The host
// attaches the owning item's ID to the resulting UI event.
type ItemAction struct {
	ID       string `json:"id,omitempty"`
	Label    string `json:"label"`
	ActionID string `json:"actionId"`
	Tone     string `json:"tone,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

type ItemField struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type Column struct {
	Label string  `json:"label"`
	Grow  float32 `json:"grow,omitempty"`
	Width float32 `json:"width,omitempty"`
	Align string  `json:"align,omitempty"`
}

type UIEvent struct {
	EventID string          `json:"eventId"`
	Kind    string          `json:"kind"`
	Action  string          `json:"action,omitempty"`
	Value   json.RawMessage `json:"value,omitempty"`
}

type ToolCallRequest struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ToolCallResult struct {
	Content any    `json:"content"`
	Error   string `json:"error,omitempty"`
}

type Notification struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	Tone  string `json:"tone,omitempty"`
}

type ActionRequest struct {
	Action      string          `json:"action"`
	Summary     string          `json:"summary"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type ActionLease struct {
	ID        string `json:"id"`
	ExpiresAt string `json:"expiresAt"`
}

type UpdateCheckRequest struct {
	OperationID      string `json:"operationId,omitempty"`
	PluginID         string `json:"pluginId"`
	InstalledVersion string `json:"installedVersion"`
	Channel          string `json:"channel"`
	TargetOS         string `json:"targetOs"`
	TargetArch       string `json:"targetArch"`
	HostVersion      string `json:"hostVersion"`
	APIProtocol      string `json:"apiProtocol"`
	AllowPrerelease  bool   `json:"allowPrerelease"`
}

type UpdateCheckResult struct {
	Releases []UpdateRelease `json:"releases"`
}

type UpdateRelease struct {
	PluginID       string           `json:"pluginId"`
	Version        string           `json:"version"`
	Channel        string           `json:"channel"`
	PublishedAt    string           `json:"publishedAt,omitempty"`
	MinHostVersion string           `json:"minHostVersion,omitempty"`
	Notes          string           `json:"notes,omitempty"`
	ManifestDigest string           `json:"manifestDigest,omitempty"`
	Artifacts      []UpdateArtifact `json:"artifacts"`
}

type UpdateArtifact struct {
	Target    string `json:"target"`
	URL       string `json:"url,omitempty"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
	Token     string `json:"token,omitempty"`
}

type UpdateFetchRequest struct {
	OperationID string         `json:"operationId,omitempty"`
	Release     UpdateRelease  `json:"release"`
	Artifact    UpdateArtifact `json:"artifact"`
	Offset      int64          `json:"offset"`
}

type UpdateFetchResult struct {
	Data       []byte `json:"data"`
	NextOffset int64  `json:"nextOffset"`
	Done       bool   `json:"done"`
}

type UpdateCancelRequest struct {
	OperationID string `json:"operationId"`
}
