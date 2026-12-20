package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/gpfister/nrf52840-hsm-cli/internal/domain"
	"github.com/gpfister/nrf52840-hsm-cli/internal/version"
)

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe failed: %v", err)
	}
	os.Stdout = w
	t.Cleanup(func() {
		os.Stdout = origStdout
	})

	fnErr := fn()
	_ = w.Close()
	os.Stdout = origStdout

	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatalf("io.Copy failed: %v", err)
	}
	_ = r.Close()
	return buf.String(), fnErr
}

func sampleDongles() []domain.DiscoveredDongle {
	return []domain.DiscoveredDongle{
		{
			Serial:       "F4CE368F12AB",
			DataPort:     "/dev/tty.hsmF4CE368F12AB",
			ConsolePort:  "/dev/tty.hsmF4CE368F12AB-debug",
			VID:          "1209",
			PID:          "0001",
			Product:      "nRF52840 HSM Dongle",
			Manufacturer: "pid.codes",
		},
		{
			Serial:       "FD54E793A75540C9",
			DataPort:     "/dev/tty.hsmFD54E793A75540C9",
			ConsolePort:  "/dev/tty.hsmFD54E793A75540C9-debug",
			VID:          "1209",
			PID:          "0001",
			Product:      "nRF52840 HSM Dongle",
			Manufacturer: "pid.codes",
		},
	}
}

func TestRunDeviceList_ProdMode(t *testing.T) {
	origEnum := enumerateDongles
	origMode := version.BuildMode
	origSerial := serialFlag
	t.Cleanup(func() {
		enumerateDongles = origEnum
		version.BuildMode = origMode
		serialFlag = origSerial
	})

	t.Setenv("HSM_SERIAL", "")
	t.Setenv("NRF52840_HSM_SERIAL", "")
	serialFlag = ""
	version.BuildMode = "prod"
	enumerateDongles = func() ([]domain.DiscoveredDongle, error) {
		return sampleDongles(), nil
	}

	out, err := captureStdout(t, func() error {
		return runDeviceList(false)
	})
	if err != nil {
		t.Fatalf("runDeviceList(false) returned error: %v", err)
	}

	want := "/dev/tty.hsmF4CE368F12AB F4CE368F12AB\n/dev/tty.hsmFD54E793A75540C9 FD54E793A75540C9\n"
	if out != want {
		t.Fatalf("prod output = %q, want %q", out, want)
	}
	if strings.Contains(out, "\n\n") {
		t.Errorf("prod output must not contain blank lines: %q", out)
	}
	if strings.Contains(out, "Connected HSM Keys") {
		t.Errorf("prod output must not contain verbose header: %q", out)
	}
}

func TestRunDeviceList_DebugMode(t *testing.T) {
	origEnum := enumerateDongles
	origMode := version.BuildMode
	origSerial := serialFlag
	t.Cleanup(func() {
		enumerateDongles = origEnum
		version.BuildMode = origMode
		serialFlag = origSerial
	})

	t.Setenv("HSM_SERIAL", "")
	t.Setenv("NRF52840_HSM_SERIAL", "")
	serialFlag = ""
	version.BuildMode = "debug"
	enumerateDongles = func() ([]domain.DiscoveredDongle, error) {
		return sampleDongles(), nil
	}

	out, err := captureStdout(t, func() error {
		return runDeviceList(false)
	})
	if err != nil {
		t.Fatalf("runDeviceList(false) returned error: %v", err)
	}

	for _, substr := range []string{
		"Connected HSM Keys (2 detected):",
		"[1] Serial / BLE:  F4CE368F12AB",
		"AT Data Port:  /dev/tty.hsmF4CE368F12AB",
		"Console Port:  /dev/tty.hsmF4CE368F12AB-debug",
		"USB ID:        1209:0001 (nRF52840 HSM Dongle)",
		"[2] Serial / BLE:  FD54E793A75540C9",
		"\n\n",
	} {
		if !strings.Contains(out, substr) {
			t.Errorf("debug output missing %q in:\n%s", substr, out)
		}
	}
}

func TestRunDeviceList_JSONInvariant(t *testing.T) {
	origEnum := enumerateDongles
	origMode := version.BuildMode
	origSerial := serialFlag
	t.Cleanup(func() {
		enumerateDongles = origEnum
		version.BuildMode = origMode
		serialFlag = origSerial
	})

	t.Setenv("HSM_SERIAL", "")
	t.Setenv("NRF52840_HSM_SERIAL", "")
	serialFlag = ""
	enumerateDongles = func() ([]domain.DiscoveredDongle, error) {
		return sampleDongles(), nil
	}

	version.BuildMode = "prod"
	prodOut, err := captureStdout(t, func() error { return runDeviceList(true) })
	if err != nil {
		t.Fatalf("prod json error: %v", err)
	}

	version.BuildMode = "debug"
	debugOut, err := captureStdout(t, func() error { return runDeviceList(true) })
	if err != nil {
		t.Fatalf("debug json error: %v", err)
	}

	if prodOut != debugOut {
		t.Fatalf("JSON output differed between prod and debug:\nprod:\n%s\ndebug:\n%s", prodOut, debugOut)
	}

	var decoded []domain.DiscoveredDongle
	if err := json.Unmarshal([]byte(prodOut), &decoded); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if len(decoded) != 2 {
		t.Fatalf("expected 2 dongles in JSON, got %d", len(decoded))
	}
}

func TestRunDeviceList_NoDevices(t *testing.T) {
	origEnum := enumerateDongles
	origMode := version.BuildMode
	origSerial := serialFlag
	t.Cleanup(func() {
		enumerateDongles = origEnum
		version.BuildMode = origMode
		serialFlag = origSerial
	})

	t.Setenv("HSM_SERIAL", "")
	t.Setenv("NRF52840_HSM_SERIAL", "")
	serialFlag = ""
	version.BuildMode = "prod"
	enumerateDongles = func() ([]domain.DiscoveredDongle, error) {
		return nil, nil
	}

	out, err := captureStdout(t, func() error {
		return runDeviceList(false)
	})
	if err != nil {
		t.Fatalf("runDeviceList(false) error: %v", err)
	}
	if out != "No HSM USB keys detected.\n" {
		t.Fatalf("unexpected no-device output: %q", out)
	}
}
