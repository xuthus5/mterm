// Package configimport reads OpenSSH client config files and delegates pure
// parsing rules to domain/sshconfig.
package configimport

import (
	"os"

	"mterm/internal/application"
	"mterm/internal/domain/sshconfig"
)

// Adapter implements the application SSH config import port.
type Adapter struct{}

var _ application.SSHConfigPort = Adapter{}

func NewAdapter() Adapter { return Adapter{} }

func (Adapter) ParseFile(path, fallbackUser string) (application.SSHConfigPreview, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return application.SSHConfigPreview{}, err
	}
	hosts, diagnostics := sshconfig.Parse(data, fallbackUser)
	return application.SSHConfigPreview{Data: data, Hosts: hosts, Diagnostics: diagnostics}, nil
}
