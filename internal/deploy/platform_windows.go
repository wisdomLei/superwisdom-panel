//go:build windows

package deploy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fsctlSetReparsePoint   = 0x000900A4
	ioReparseTagMountPoint = 0xA0000003
)

func entryIsReparsePoint(path string) bool {
	attributes, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(path))
	return err == nil && attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func pathHasReparsePoint(path string) (bool, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	volume := filepath.VolumeName(absolute)
	if volume == "" {
		return false, errors.New("path has no local volume")
	}
	current := volume + string(filepath.Separator)
	rest := strings.TrimPrefix(absolute, volume)
	for _, part := range strings.Split(rest, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		attributes, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(current))
		switch {
		case err == nil:
			if attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
				return true, nil
			}
		case errors.Is(err, windows.ERROR_FILE_NOT_FOUND), errors.Is(err, windows.ERROR_PATH_NOT_FOUND):
			return false, nil
		default:
			return false, err
		}
	}
	return false, nil
}

func secureDirectory(path string) error {
	userSID, err := currentUserSID()
	if err != nil {
		return err
	}
	sddl := "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	if userSID != "S-1-5-18" && userSID != "S-1-5-32-544" {
		sddl += "(A;OICI;FA;;;" + userSID + ")"
	}
	descriptor, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		dacl,
		nil,
	)
}

func currentUserSID() (string, error) {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String(), nil
}

func ensureSecureDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return secureDirectory(path)
}

func atomicReplace(source, destination string) error {
	from, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(destination)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

type mountPointReparseBuffer struct {
	ReparseTag           uint32
	ReparseDataLength    uint16
	Reserved             uint16
	SubstituteNameOffset uint16
	SubstituteNameLength uint16
	PrintNameOffset      uint16
	PrintNameLength      uint16
	PathBuffer           [1]uint16
}

func createDirectoryLink(target, link string) error {
	if err := os.Mkdir(link, 0o750); err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(link)
		}
	}()

	absolute, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	substitute := `\??\` + absolute
	substituteUTF16, err := windows.UTF16FromString(substitute)
	if err != nil {
		return err
	}
	printUTF16, err := windows.UTF16FromString(absolute)
	if err != nil {
		return err
	}
	pathBytes := (len(substituteUTF16) + len(printUTF16)) * 2
	totalBytes := 8 + 8 + pathBytes
	buffer := make([]byte, totalBytes)
	header := (*mountPointReparseBuffer)(unsafe.Pointer(&buffer[0]))
	header.ReparseTag = ioReparseTagMountPoint
	header.ReparseDataLength = uint16(8 + pathBytes)
	header.SubstituteNameOffset = 0
	header.SubstituteNameLength = uint16((len(substituteUTF16) - 1) * 2)
	header.PrintNameOffset = uint16(len(substituteUTF16) * 2)
	header.PrintNameLength = uint16((len(printUTF16) - 1) * 2)
	pathBuffer := buffer[16:]
	for index, value := range substituteUTF16 {
		*(*uint16)(unsafe.Pointer(&pathBuffer[index*2])) = value
	}
	offset := len(substituteUTF16) * 2
	for index, value := range printUTF16 {
		*(*uint16)(unsafe.Pointer(&pathBuffer[offset+index*2])) = value
	}

	pathUTF16, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(
		pathUTF16,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return fmt.Errorf("open junction path: %w", err)
	}
	defer windows.CloseHandle(handle)
	var returned uint32
	if err := windows.DeviceIoControl(
		handle,
		fsctlSetReparsePoint,
		&buffer[0],
		uint32(len(buffer)),
		nil,
		0,
		&returned,
		nil,
	); err != nil {
		return fmt.Errorf("set junction reparse point: %w", err)
	}
	cleanup = false
	return nil
}

func localAbsolutePathProblem(clean string, allowRoot bool) string {
	volume := filepath.VolumeName(clean)
	if volume == "" {
		return "must include a local volume"
	}
	if !allowRoot && (clean == volume || clean == volume+string(filepath.Separator)) {
		return "must not be a volume root"
	}
	return ""
}

// makeEntrypointExecutable is a no-op on Windows; executable bits do not exist.
func makeEntrypointExecutable(string, Release) error {
	return nil
}

// applyServiceOwnership is a no-op on Windows; the service account is fixed by
// the WinSW configuration.
func applyServiceOwnership(string, string, string, bool, []string) error {
	return nil
}

func availableDiskBytes(path string) (uint64, error) {
	pointer, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var free, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(pointer, &free, &total, &totalFree); err != nil {
		return 0, err
	}
	return free, nil
}
