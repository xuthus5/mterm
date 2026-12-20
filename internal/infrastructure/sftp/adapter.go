package sftpx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	pkgSftp "github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"mterm/internal/application"
)

// Adapter implements application.SFTPPort.
type Adapter struct{}

var _ application.SFTPPort = Adapter{}

func NewAdapter() Adapter { return Adapter{} }

func (Adapter) Open(ctx context.Context, transport application.SSHTransport, packetSize int) (application.SFTPClient, error) {
	raw, ok := transport.(interface{ RawClient() *ssh.Client })
	if !ok || raw.RawClient() == nil {
		return nil, errors.New("缺少 SSH 传输通道")
	}
	fs, err := NewWithOptionsContext(ctx, raw.RawClient(), Options{PacketSize: packetSize})
	if err != nil {
		return nil, err
	}
	return fs, nil
}

func (Adapter) IsLogicalError(err error) bool {
	if err == nil {
		return true
	}
	if errors.Is(err, pkgSftp.ErrSSHFxNoConnection) || errors.Is(err, pkgSftp.ErrSSHFxConnectionLost) {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, fs.ErrPermission) || errors.Is(err, os.ErrPermission) ||
		errors.Is(err, fs.ErrExist) || errors.Is(err, os.ErrExist) ||
		errors.Is(err, pkgSftp.ErrSSHFxOpUnsupported) {
		return true
	}
	var status *pkgSftp.StatusError
	if errors.As(err, &status) {
		switch status.Code {
		case 6, 7:
			return false
		default:
			return true
		}
	}
	return false
}

func (Adapter) Owner(info fs.FileInfo) string {
	if stat, ok := info.Sys().(*pkgSftp.FileStat); ok && stat != nil {
		return fmt.Sprintf("%d:%d", stat.UID, stat.GID)
	}
	if info == nil {
		return ""
	}
	if owner, ok := info.Sys().(interface{ Uid() uint32 }); ok {
		return fmt.Sprintf("%d", owner.Uid())
	}
	return ""
}
