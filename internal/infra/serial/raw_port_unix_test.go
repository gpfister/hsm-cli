//go:build unix

package serial

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"go.bug.st/serial"
	"golang.org/x/sys/unix"
)

func TestRawFilePort_ReadTimeout_DeadlineAndPollFallback(t *testing.T) {
	for _, tc := range []struct {
		name            string
		disableDeadline bool
	}{
		{name: "SetReadDeadline", disableDeadline: false},
		{name: "UnixPollFallback", disableDeadline: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rFile, wFile, err := os.Pipe()
			if err != nil {
				t.Fatalf("os.Pipe() failed: %v", err)
			}
			defer rFile.Close()
			defer wFile.Close()

			port := &rawFilePort{
				file:            rFile,
				disableDeadline: tc.disableDeadline,
			}
			if err := port.SetReadTimeout(25 * time.Millisecond); err != nil {
				t.Fatalf("SetReadTimeout failed: %v", err)
			}

			buf := make([]byte, 64)
			start := time.Now()
			n, err := port.Read(buf)
			elapsed := time.Since(start)

			if err != nil {
				t.Fatalf("expected nil error on read timeout, got: %v", err)
			}
			if n != 0 {
				t.Fatalf("expected 0 bytes on timeout, got %d", n)
			}
			if elapsed < 15*time.Millisecond {
				t.Errorf("read returned too early (%v) for 25ms timeout", elapsed)
			}
			if elapsed > 250*time.Millisecond {
				t.Errorf("read took too long (%v) for 25ms timeout", elapsed)
			}
		})
	}
}

func TestRawFilePort_SendCommand_RoundTrip(t *testing.T) {
	// Pipe 1: host writes command -> device reads command
	devIn, hostOut, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() failed: %v", err)
	}
	defer devIn.Close()
	defer hostOut.Close()

	// Pipe 2: device writes response -> host reads response
	hostIn, devOut, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() failed: %v", err)
	}
	defer hostIn.Close()
	defer devOut.Close()

	// Simulate device responder goroutine
	errCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 128)
		n, readErr := devIn.Read(buf)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			errCh <- readErr
			return
		}
		gotCmd := string(buf[:n])
		if gotCmd != "AT+STATUS?\r\n" {
			errCh <- fmt.Errorf("unexpected command: %q", gotCmd)
			return
		}
		_, writeErr := devOut.WriteString("+STATUS: CONFIGURED=1,AUTH=0\r\nOK\r\n")
		errCh <- writeErr
	}()

	readerPort := &rawFilePort{file: hostIn, disableDeadline: true}
	writerPort := &rawFilePort{file: hostOut}
	duplex := &struct {
		*rawFilePort
		writer *rawFilePort
	}{
		rawFilePort: readerPort,
		writer:      writerPort,
	}

	// Wrap duplex to route Write to writerPort and Read/Reset/Timeout/Close to readerPort.
	tr := &SerialATTransport{
		port: &duplexRawPort{reader: duplex.rawFilePort, writer: duplex.writer},
		path: "/dev/tty.hsmTEST0",
	}

	lines, err := tr.SendCommand("AT+STATUS?", 500*time.Millisecond)
	if err != nil {
		t.Fatalf("SendCommand failed: %v", err)
	}
	if devErr := <-errCh; devErr != nil {
		t.Fatalf("device goroutine error: %v", devErr)
	}
	if len(lines) != 1 || lines[0] != "+STATUS: CONFIGURED=1,AUTH=0" {
		t.Fatalf("unexpected response lines: %v", lines)
	}
}

type duplexRawPort struct {
	reader *rawFilePort
	writer *rawFilePort
}

func (d *duplexRawPort) Read(p []byte) (int, error)         { return d.reader.Read(p) }
func (d *duplexRawPort) Write(p []byte) (int, error)        { return d.writer.Write(p) }
func (d *duplexRawPort) ResetInputBuffer() error            { return d.reader.ResetInputBuffer() }
func (d *duplexRawPort) SetReadTimeout(t time.Duration) error { return d.reader.SetReadTimeout(t) }
func (d *duplexRawPort) Close() error {
	_ = d.reader.Close()
	return d.writer.Close()
}

func TestRawFilePort_ResetInputBuffer_DrainsAndBounded(t *testing.T) {
	rFile, wFile, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() failed: %v", err)
	}
	defer rFile.Close()
	defer wFile.Close()

	port := &rawFilePort{file: rFile}

	// Idle drain should return almost immediately and well within 50ms.
	startIdle := time.Now()
	if err := port.ResetInputBuffer(); err != nil {
		t.Fatalf("idle ResetInputBuffer failed: %v", err)
	}
	if elapsed := time.Since(startIdle); elapsed > 50*time.Millisecond {
		t.Errorf("idle ResetInputBuffer exceeded 50ms bound: %v", elapsed)
	}

	// Write stale bytes and verify ResetInputBuffer drains them cleanly.
	if _, err := wFile.WriteString("STALE_BYTES_12345\r\n"); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	startDrain := time.Now()
	if err := port.ResetInputBuffer(); err != nil {
		t.Fatalf("ResetInputBuffer with pending bytes failed: %v", err)
	}
	if elapsed := time.Since(startDrain); elapsed > 50*time.Millisecond {
		t.Errorf("ResetInputBuffer exceeded 50ms bound: %v", elapsed)
	}

	_ = port.SetReadTimeout(10 * time.Millisecond)
	buf := make([]byte, 64)
	n, err := port.Read(buf)
	if err != nil {
		t.Fatalf("Read after ResetInputBuffer failed: %v", err)
	}
	if n != 0 {
		t.Errorf("expected 0 bytes after ResetInputBuffer, got %d (%q)", n, string(buf[:n]))
	}
}

func TestOpenAT_FallbackBehavior(t *testing.T) {
	origSerialOpen := serialOpenFn
	origRawOpen := openRawPortFn
	t.Cleanup(func() {
		serialOpenFn = origSerialOpen
		openRawPortFn = origRawOpen
	})

	t.Run("ENOTTY_TriggersFallback", func(t *testing.T) {
		rawCalled := false
		mockRaw := newMockPort("OK\r\n")

		serialOpenFn = func(portName string, mode *serial.Mode) (serial.Port, error) {
			return nil, fmt.Errorf("tcgets failed: %w", unix.ENOTTY)
		}
		openRawPortFn = func(portPath string) (serialPort, error) {
			rawCalled = true
			return mockRaw, nil
		}

		tr, err := OpenAT("/dev/tty.hsmF7820A1E3B160")
		if err != nil {
			t.Fatalf("expected OpenAT fallback to succeed, got: %v", err)
		}
		defer tr.Close()

		if !rawCalled {
			t.Fatal("expected openRawPortFn to be called on ENOTTY")
		}
		if tr.PortName() != "/dev/tty.hsmF7820A1E3B160" {
			t.Errorf("unexpected PortName: %q", tr.PortName())
		}
	})

	t.Run("EACCES_NotMasked", func(t *testing.T) {
		rawCalled := false

		serialOpenFn = func(portName string, mode *serial.Mode) (serial.Port, error) {
			return nil, fmt.Errorf("open failed: %w", unix.EACCES)
		}
		openRawPortFn = func(portPath string) (serialPort, error) {
			rawCalled = true
			return newMockPort(""), nil
		}

		tr, err := OpenAT("/dev/tty.hsmF7820A1E3B160")
		if err == nil {
			tr.Close()
			t.Fatal("expected OpenAT to fail on EACCES, got nil")
		}
		if rawCalled {
			t.Fatal("openRawPortFn must NOT be called when serial.Open fails with EACCES")
		}
		if !errors.Is(err, os.ErrPermission) && !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("expected permission error, got: %v", err)
		}
	})
}
