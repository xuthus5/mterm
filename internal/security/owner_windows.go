//go:build windows

package security

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func fileOwnedByCurrentUser(path string, _ os.FileInfo) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false, fmt.Errorf("%w: %s 无法读取所有者: %v", ErrUnsafePermission, path, err)
	}
	if sd == nil {
		return false, fmt.Errorf("%w: %s 无法读取所有者", ErrUnsafePermission, path)
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false, fmt.Errorf("%w: %s 无法读取所有者: %v", ErrUnsafePermission, path, err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false, fmt.Errorf("%w: 无法读取当前用户: %v", ErrUnsafePermission, err)
	}
	return windows.EqualSid(owner, user.User.Sid), nil
}
