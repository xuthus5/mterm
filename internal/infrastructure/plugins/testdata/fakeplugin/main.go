package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	pluginapi "mterm/pkg/pluginapi/v1"
)

type behavior struct {
	CrashOnInit          bool            `json:"crashOnInit"`
	ExitAfterInitMs      int             `json:"exitAfterInitMs"`
	InitDelayMs          int             `json:"initDelayMs"`
	MalformedStdout      bool            `json:"malformedStdout"`
	InvalidAPI           bool            `json:"invalidApi"`
	Unhealthy            bool            `json:"unhealthy"`
	ExtraEntry           bool            `json:"extraEntry"`
	OpenText             string          `json:"openText"`
	OpenError            string          `json:"openError"`
	SlowOpenMs           int             `json:"slowOpenMs"`
	BadUI                bool            `json:"badUi"`
	HostCall             string          `json:"hostCall"`
	HostParams           json.RawMessage `json:"hostParams"`
	CrashAfterOpen       bool            `json:"crashAfterOpen"`
	ConfigReject         bool            `json:"configReject"`
	IgnoreShutdown       bool            `json:"ignoreShutdown"`
	UpdatePackageFile    string          `json:"updatePackageFile"`
	UpdateVersion        string          `json:"updateVersion"`
	UpdateChannel        string          `json:"updateChannel"`
	UpdateTarget         string          `json:"updateTarget"`
	UpdateSize           int64           `json:"updateSize"`
	UpdateSHA256         string          `json:"updateSha256"`
	UpdateBadSHA256      bool            `json:"updateBadSha256"`
	UpdateChunkSize      int             `json:"updateChunkSize"`
	UpdateDelayMs        int             `json:"updateDelayMs"`
	UpdateManifestDigest string          `json:"updateManifestDigest"`
	UpdateFetchRecord    string          `json:"updateFetchRecord"`
	UpdateCancelRecord   string          `json:"updateCancelRecord"`
	SpawnChild           bool            `json:"spawnChild"`
	StderrLines          []string        `json:"stderrLines"`
	CrashOnVersion       string          `json:"crashOnVersion"`
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--sleep-child" {
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	}
	raw, _ := os.ReadFile("behavior.json")
	var cfg behavior
	_ = json.Unmarshal(raw, &cfg)
	if cfg.CrashOnInit {
		fmt.Fprintln(os.Stderr, "fake plugin crash on init")
		os.Exit(2)
	}
	if cfg.MalformedStdout {
		fmt.Fprintln(os.Stdout, "not-json-rpc")
		os.Exit(0)
	}
	for _, line := range cfg.StderrLines {
		fmt.Fprintln(os.Stderr, line)
	}
	if cfg.SpawnChild {
		spawnSleepChild()
	}
	reader := bufio.NewReaderSize(os.Stdin, 64<<10)
	writer := bufio.NewWriterSize(os.Stdout, 64<<10)
	write := func(value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if _, err := writer.Write(append(data, '\n')); err != nil {
			return err
		}
		return writer.Flush()
	}
	var updateMu sync.Mutex
	cancelled := map[string]bool{}
	for {
		line, err := reader.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			serve(line, cfg, reader, write, &updateMu, cancelled)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				os.Exit(6)
			}
			return
		}
	}
}

func serve(line []byte, cfg behavior, reader *bufio.Reader, write func(any) error, updateMu *sync.Mutex, cancelled map[string]bool) {
	var request pluginapi.RPCRequest
	if json.Unmarshal(line, &request) != nil {
		return
	}
	respond := func(result any) {
		raw, _ := json.Marshal(result)
		_ = write(pluginapi.RPCResponse{JSONRPC: pluginapi.JSONRPCVersion, ID: request.ID, Result: raw})
	}
	fail := func(code int, message string) {
		_ = write(pluginapi.RPCResponse{JSONRPC: pluginapi.JSONRPCVersion, ID: request.ID, Error: &pluginapi.RPCError{Code: code, Message: message}})
	}
	switch request.Method {
	case pluginapi.MethodInitialize:
		var params pluginapi.InitializeParams
		_ = json.Unmarshal(request.Params, &params)
		if cfg.CrashOnVersion != "" && params.PluginVersion == cfg.CrashOnVersion {
			fmt.Fprintln(os.Stderr, "fake plugin crashing on version "+params.PluginVersion)
			os.Exit(7)
		}
		if params.PluginID == "com.example.slow-init" {
			time.Sleep(10 * time.Second)
		}
		if cfg.InitDelayMs > 0 {
			time.Sleep(time.Duration(cfg.InitDelayMs) * time.Millisecond)
		}
		entries := append([]pluginapi.Entry(nil), params.DeclaredEntries...)
		if cfg.ExtraEntry {
			entries = append(entries, pluginapi.Entry{ID: "extra", Location: "session.toolbar", Label: "Extra", Surface: "session.dock", Scope: "application"})
		}
		apiVersion := pluginapi.Version
		if cfg.InvalidAPI {
			apiVersion = "mterm.plugin/v2"
		}
		respond(pluginapi.InitializeResult{
			APIVersion: apiVersion, PluginID: params.PluginID, PluginVersion: params.PluginVersion,
			Capabilities: []string{"ui", "update"}, Entries: entries, Healthy: !cfg.Unhealthy,
		})
		if cfg.ExitAfterInitMs > 0 {
			go func() {
				time.Sleep(time.Duration(cfg.ExitAfterInitMs) * time.Millisecond)
				os.Exit(3)
			}()
		}
	case pluginapi.MethodInitialized:
	case pluginapi.MethodHealth:
		respond(map[string]any{"healthy": true, "message": "ok"})
	case pluginapi.MethodShutdown:
		respond(map[string]any{})
		if !cfg.IgnoreShutdown {
			os.Exit(0)
		}
	case pluginapi.MethodCancel:
	case pluginapi.MethodUICall:
		var requestUI pluginapi.UIRequest
		_ = json.Unmarshal(request.Params, &requestUI)
		if cfg.SlowOpenMs > 0 && requestUI.Action == "open" {
			time.Sleep(time.Duration(cfg.SlowOpenMs) * time.Millisecond)
		}
		if requestUI.Action == "config" && cfg.ConfigReject {
			fail(-32000, "config rejected by fake plugin")
			return
		}
		if requestUI.Action == "open" && cfg.OpenError != "" {
			fail(-32000, cfg.OpenError)
			return
		}
		text := cfg.OpenText
		if text == "" {
			text = "fake plugin ready"
		}
		if requestUI.Action == "config" {
			text = "config applied"
		}
		if cfg.HostCall != "" && requestUI.Action == "open" {
			params := cfg.HostParams
			if len(params) == 0 {
				params = json.RawMessage(`{}`)
			}
			_ = write(pluginapi.RPCRequest{JSONRPC: "2.0", ID: json.RawMessage(`"host-1"`), Method: cfg.HostCall, Params: params})
			for {
				replyLine, readErr := reader.ReadBytes('\n')
				if readErr != nil {
					os.Exit(4)
				}
				var reply pluginapi.RPCResponse
				if json.Unmarshal(replyLine, &reply) == nil && string(reply.ID) == `"host-1"` {
					if reply.Error != nil {
						text = reply.Error.Message
					} else {
						text = string(reply.Result)
					}
					break
				}
			}
		}
		if cfg.BadUI {
			respond(pluginapi.UIResponse{Revision: 1, View: pluginapi.View{Type: "webview"}})
			return
		}
		respond(pluginapi.UIResponse{Revision: 2, Title: "Fake Plugin", View: pluginapi.View{
			Type: "page", Children: []pluginapi.View{{Type: "text", Text: text}},
		}})
		if cfg.CrashAfterOpen && requestUI.Action == "open" {
			os.Exit(5)
		}
	case pluginapi.MethodUpdateCheck:
		var req pluginapi.UpdateCheckRequest
		_ = json.Unmarshal(request.Params, &req)
		version := cfg.UpdateVersion
		if version == "" {
			version = "1.1.0"
		}
		channel := cfg.UpdateChannel
		if channel == "" {
			channel = "stable"
		}
		target := cfg.UpdateTarget
		if target == "" {
			target = req.TargetOS + "-" + req.TargetArch
		}
		sha := cfg.UpdateSHA256
		if sha == "" {
			sha = strings.Repeat("0", 64)
		}
		if cfg.UpdateBadSHA256 {
			sha = strings.Repeat("f", 64)
		}
		respond(pluginapi.UpdateCheckResult{Releases: []pluginapi.UpdateRelease{{
			PluginID: req.PluginID, Version: version, Channel: channel, Notes: "callback update",
			ManifestDigest: cfg.UpdateManifestDigest,
			Artifacts:      []pluginapi.UpdateArtifact{{Target: target, Size: cfg.UpdateSize, SHA256: sha, Signature: "fake-signature"}},
		}}})
	case pluginapi.MethodUpdateFetch:
		var req pluginapi.UpdateFetchRequest
		_ = json.Unmarshal(request.Params, &req)
		if req.OperationID == "" {
			fail(-32602, "missing operation id")
			return
		}
		if cfg.UpdateFetchRecord != "" {
			_ = os.WriteFile(cfg.UpdateFetchRecord, []byte(req.OperationID), 0o600)
		}
		if cfg.UpdateDelayMs > 0 {
			time.Sleep(time.Duration(cfg.UpdateDelayMs) * time.Millisecond)
		}
		if cfg.UpdatePackageFile == "" {
			fail(-32000, "no update package configured")
			return
		}
		updateMu.Lock()
		wasCancelled := cancelled[req.OperationID]
		updateMu.Unlock()
		if wasCancelled {
			fail(-32000, "cancelled")
			return
		}
		data, err := os.ReadFile(cfg.UpdatePackageFile)
		if err != nil {
			fail(-32000, "update package unavailable")
			return
		}
		if req.Offset < 0 || req.Offset > int64(len(data)) {
			fail(-32602, "offset invalid")
			return
		}
		chunk := cfg.UpdateChunkSize
		if chunk <= 0 || chunk > pluginapi.MaxUpdateChunk {
			chunk = 64 << 10
		}
		end := req.Offset + int64(chunk)
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		respond(pluginapi.UpdateFetchResult{Data: data[req.Offset:end], NextOffset: end, Done: end == int64(len(data))})
	case pluginapi.MethodUpdateCancel:
		var req pluginapi.UpdateCancelRequest
		_ = json.Unmarshal(request.Params, &req)
		if cfg.UpdateCancelRecord != "" && req.OperationID != "" {
			_ = os.WriteFile(cfg.UpdateCancelRecord, []byte(req.OperationID), 0o600)
		}
		updateMu.Lock()
		cancelled[req.OperationID] = true
		updateMu.Unlock()
		respond(map[string]any{"ok": true})
	default:
		if len(request.ID) > 0 {
			fail(-32601, "method not found")
		}
	}
}

func spawnSleepChild() {
	proc, err := os.StartProcess(os.Args[0], []string{os.Args[0], "--sleep-child"}, &os.ProcAttr{Dir: ".", Env: os.Environ(), Files: []*os.File{os.Stdin, os.Stdout, os.Stderr}})
	if err != nil {
		return
	}
	_ = os.WriteFile("child.pid", []byte(fmt.Sprint(proc.Pid)), 0o600)
	_ = proc.Release()
}
