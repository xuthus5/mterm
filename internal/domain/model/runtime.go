package model

// WindowState mirrors MyGo's window geometry, including Windows pixel
// bounds. The JSON shape is intentionally identical to mygo.WindowState so
// the bbolt adapter can preserve every field verbatim.
type WindowState struct {
	X           int  `json:"x"`
	Y           int  `json:"y"`
	Width       int  `json:"width"`
	Height      int  `json:"height"`
	Maximized   bool `json:"maximized,omitempty"`
	FullScreen  bool `json:"fullScreen,omitempty"`
	PixelX      int  `json:"pixelX,omitzero"`
	PixelY      int  `json:"pixelY,omitzero"`
	PixelWidth  int  `json:"pixelWidth,omitzero"`
	PixelHeight int  `json:"pixelHeight,omitzero"`
}

// HostKeyMaterial is the protocol-neutral part of an SSH host key used by
// the application and presentation layers. Raw is the SSH wire encoding.
type HostKeyMaterial struct {
	Type        string
	Fingerprint string
	Raw         []byte
}

// TrustedHostEntry is one parsed known_hosts entry for management views.
type TrustedHostEntry struct {
	Host        string
	Type        string
	Fingerprint string
	Marker      string
	Line        int
}

// HostKeyStatus is the result of checking a host key against known_hosts.
type HostKeyStatus string

const (
	HostKeyMatch   HostKeyStatus = "match"
	HostKeyUnknown HostKeyStatus = "unknown"
	HostKeyChanged HostKeyStatus = "changed"
)

// KeyFileInfo is the local-key inspection result needed by host forms.
type KeyFileInfo struct {
	Exists    bool
	Encrypted bool
	OpenPerm  bool
	PublicKey string
}

// LocalKeyInfo is one private key discovered in a local SSH directory.
type LocalKeyInfo struct {
	Name      string
	Path      string
	PublicKey string
	Encrypted bool
	OpenPerm  bool
}
