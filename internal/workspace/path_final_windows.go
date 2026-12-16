package workspace

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

func resolveFinalPath(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	buffer := make([]uint16, 32768)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(file.Fd()), &buffer[0], uint32(len(buffer)), 0)
		if err != nil {
			return "", err
		}
		if n < uint32(len(buffer)) {
			final := strings.TrimPrefix(windows.UTF16ToString(buffer[:n]), `\\?\`)
			if strings.HasPrefix(final, `UNC\`) {
				final = `\\` + strings.TrimPrefix(final, `UNC\`)
			}
			return final, nil
		}
		buffer = make([]uint16, n+1)
	}
}
