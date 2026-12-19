//go:build windows

package serial

import "fmt"

func isRawDeviceFallbackErr(_ error) bool {
	return false
}

func openRawPort(portPath string) (serialPort, error) {
	return nil, fmt.Errorf("raw character-device fallback is not supported on windows for %s", portPath)
}
