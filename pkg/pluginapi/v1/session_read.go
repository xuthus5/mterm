package v1

import "encoding/json"

const (
	HostMethodSessionSystemSnapshot = "host.session.system.snapshot"
	HostMethodSessionKubectl        = "host.session.kubectl"
	HostMethodSessionTerminalInsert = "host.session.terminal.insert"
)

const (
	HostErrorReasonSessionUnavailable     = "session_unavailable"
	HostErrorReasonSessionDisconnected    = "session_disconnected"
	HostErrorReasonSessionMismatch        = "session_mismatch"
	HostErrorReasonRemoteUnsupported      = "remote_unsupported"
	HostErrorReasonRemoteReadFailed       = "remote_read_failed"
	HostErrorReasonRemoteTimeout          = "remote_timeout"
	HostErrorReasonKubectlMissing         = "kubectl_missing"
	HostErrorReasonKubectlForbidden       = "kubectl_forbidden"
	HostErrorReasonKubectlUnauthorized    = "kubectl_unauthorized"
	HostErrorReasonKubectlContextNotFound = "kubectl_context_not_found"
	HostErrorReasonKubectlNotFound        = "kubectl_not_found"
	HostErrorReasonKubectlUnreachable     = "kubectl_unreachable"
	HostErrorReasonKubectlTimeout         = "kubectl_timeout"
	HostErrorReasonKubectlFailed          = "kubectl_failed"
	HostErrorReasonTerminalUnavailable    = "terminal_unavailable"
	HostErrorReasonTerminalBusy           = "terminal_busy"
	HostErrorReasonInvalidText            = "invalid_text"
)

const (
	KubectlOperationContexts = "contexts"
	KubectlOperationList     = "list"
	KubectlOperationGet      = "get"
	KubectlOperationLogs     = "logs"
)

type SessionSystemSnapshotRequest struct {
	SessionKey string `json:"sessionKey"`
}

type SessionTerminalInsertRequest struct {
	SessionKey string `json:"sessionKey"`
	Text       string `json:"text"`
}

type SessionTerminalInsertResult struct {
	Inserted bool `json:"inserted"`
	Length   int  `json:"length"`
}

type SessionCPUTime struct {
	User    float64 `json:"user"`
	Nice    float64 `json:"nice"`
	System  float64 `json:"system"`
	Idle    float64 `json:"idle"`
	IOWait  float64 `json:"iowait"`
	IRQ     float64 `json:"irq"`
	SoftIRQ float64 `json:"softirq"`
	Steal   float64 `json:"steal"`
}

type SessionSystemCPU struct {
	Total        SessionCPUTime   `json:"total"`
	Cores        []SessionCPUTime `json:"cores,omitempty"`
	LogicalCores int              `json:"logicalCores"`
}

type SessionSystemMemory struct {
	TotalBytes     uint64 `json:"totalBytes"`
	AvailableBytes uint64 `json:"availableBytes"`
	FreeBytes      uint64 `json:"freeBytes"`
	SwapTotalBytes uint64 `json:"swapTotalBytes"`
	SwapFreeBytes  uint64 `json:"swapFreeBytes"`
	CachedBytes    uint64 `json:"cachedBytes,omitempty"`
}

type SessionDiskStats struct {
	Mountpoint     string `json:"mountpoint"`
	TotalBytes     uint64 `json:"totalBytes"`
	UsedBytes      uint64 `json:"usedBytes"`
	AvailableBytes uint64 `json:"availableBytes"`
}

type SessionNetworkStats struct {
	Name      string `json:"name"`
	BytesRecv uint64 `json:"bytesRecv"`
	BytesSent uint64 `json:"bytesSent"`
	ErrorsIn  uint64 `json:"errorsIn"`
	ErrorsOut uint64 `json:"errorsOut"`
	DropIn    uint64 `json:"dropIn"`
	DropOut   uint64 `json:"dropOut"`
}

type SessionProcessStats struct {
	PID           int32   `json:"pid"`
	Name          string  `json:"name"`
	User          string  `json:"user,omitempty"`
	Status        string  `json:"status,omitempty"`
	CPUPercent    float64 `json:"cpuPercent"`
	MemoryPercent float64 `json:"memoryPercent"`
	ResidentBytes uint64  `json:"residentBytes"`
}

type SessionSystemSnapshot struct {
	Hostname             string                `json:"hostname"`
	OS                   string                `json:"os"`
	Platform             string                `json:"platform"`
	UptimeSeconds        uint64                `json:"uptimeSeconds"`
	LoadAvg              []float64             `json:"loadAvg,omitempty"`
	CPU                  SessionSystemCPU      `json:"cpu"`
	Memory               SessionSystemMemory   `json:"memory"`
	Disks                []SessionDiskStats    `json:"disks,omitempty"`
	Networks             []SessionNetworkStats `json:"networks,omitempty"`
	Processes            []SessionProcessStats `json:"processes,omitempty"`
	DisksUnavailable     bool                  `json:"disksUnavailable,omitempty"`
	NetworksUnavailable  bool                  `json:"networksUnavailable,omitempty"`
	ProcessesUnavailable bool                  `json:"processesUnavailable,omitempty"`
}

type SessionKubectlRequest struct {
	SessionKey        string `json:"sessionKey"`
	Operation         string `json:"operation"`
	Resource          string `json:"resource,omitempty"`
	Namespace         string `json:"namespace,omitempty"`
	Name              string `json:"name,omitempty"`
	Context           string `json:"context,omitempty"`
	Container         string `json:"container,omitempty"`
	RelatedObjectKind string `json:"relatedObjectKind,omitempty"`
	RelatedObjectName string `json:"relatedObjectName,omitempty"`
	LabelSelector     string `json:"labelSelector,omitempty"`
	FieldSelector     string `json:"fieldSelector,omitempty"`
}

type SessionKubectlResult struct {
	Contexts       []string        `json:"contexts,omitempty"`
	CurrentContext string          `json:"currentContext,omitempty"`
	Object         json.RawMessage `json:"object,omitempty"`
	Logs           string          `json:"logs,omitempty"`
}
