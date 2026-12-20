package sftpx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"

	pkgSftp "github.com/pkg/sftp"
)

func TestAdapterIsLogicalError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"no connection sentinel", pkgSftp.ErrSSHFxNoConnection, false},
		{"connection lost sentinel", pkgSftp.ErrSSHFxConnectionLost, false},
		{"wrapped connection lost", fmt.Errorf("read: %w", pkgSftp.ErrSSHFxConnectionLost), false},
		{"status no connection", &pkgSftp.StatusError{Code: 6}, false},
		{"status connection lost", &pkgSftp.StatusError{Code: 7}, false},
		{"permission", os.ErrPermission, true},
		{"not exist", os.ErrNotExist, true},
		{"unsupported", pkgSftp.ErrSSHFxOpUnsupported, true},
		{"other status", &pkgSftp.StatusError{Code: 2}, true},
		{"canceled", context.Canceled, true},
		{"network reset", errors.New("connection reset by peer"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := (Adapter{}).IsLogicalError(tc.err); got != tc.want {
				t.Fatalf("IsLogicalError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
