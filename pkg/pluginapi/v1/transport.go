package v1

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// Host method names exposed by mterm v1. Permissions are still checked by the
// host for each call; listing a method here does not grant access.
const (
	HostMethodHostsList      = "host.hosts.list"
	HostMethodSessionGet     = "host.session.get"
	HostMethodStorageGet     = "host.storage.get"
	HostMethodStorageSet     = "host.storage.set"
	HostMethodStorageDelete  = "host.storage.delete"
	HostMethodStorageList    = "host.storage.list"
	HostMethodSecretsGet     = "host.secrets.get"
	HostMethodSecretsSet     = "host.secrets.set"
	HostMethodSecretsDelete  = "host.secrets.delete"
	HostMethodNotify         = "host.notify"
	HostMethodClipboardWrite = "host.clipboard.write"
	HostMethodLinksOpen      = "host.links.open"
	HostMethodSSHExecute     = "host.ssh.execute"
	HostMethodSFTPRead       = "host.sftp.read"
	HostMethodSFTPWrite      = "host.sftp.write"
	HostMethodTunnelsList    = "host.tunnels.list"
	HostMethodTunnelsStart   = "host.tunnels.start"
	HostMethodTunnelsStop    = "host.tunnels.stop"
	HostMethodActionRequest  = "host.action.request"
	HostMethodActionComplete = "host.action.complete"
)

// ReadFrame reads one newline-delimited protocol frame. Lines longer than max
// are rejected without allocating unbounded memory.
func ReadFrame(r *bufio.Reader, max int) ([]byte, error) {
	if max <= 0 || max > MaxFrameBytes {
		max = MaxFrameBytes
	}
	var out []byte
	for {
		part, prefix, err := r.ReadLine()
		if len(out)+len(part) > max {
			return nil, errors.New("plugin protocol frame exceeds limit")
		}
		out = append(out, part...)
		if !prefix {
			if err != nil {
				return nil, err
			}
			out = bytes.TrimSpace(out)
			if len(out) > 0 && !utf8.Valid(out) {
				return nil, errors.New("plugin protocol frame is not UTF-8")
			}
			return out, nil
		}
	}
}

// WriteJSON writes one JSON value as a single newline-delimited protocol
// frame. It never writes bytes after a partial error.
func WriteJSON(w io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) == 0 || len(data) > MaxFrameBytes || !utf8.Valid(data) || bytes.ContainsAny(data, "\r\n") {
		return errors.New("plugin protocol frame invalid or exceeds limit")
	}
	_, err = w.Write(append(data, '\n'))
	return err
}

func WriteResult(w io.Writer, id json.RawMessage, result any) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return WriteJSON(w, RPCResponse{JSONRPC: JSONRPCVersion, ID: id, Result: raw})
}

func WriteError(w io.Writer, id json.RawMessage, code int, message string) error {
	if len(message) > 1024 {
		cut := 1024
		for cut > 0 && !utf8.RuneStart(message[cut]) {
			cut--
		}
		message = message[:cut] + "…"
	}
	return WriteJSON(w, RPCResponse{JSONRPC: JSONRPCVersion, ID: id, Error: &RPCError{Code: code, Message: message}})
}

func WriteNotification(w io.Writer, method string, params any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return WriteJSON(w, RPCNotification{JSONRPC: JSONRPCVersion, Method: method, Params: raw})
}
