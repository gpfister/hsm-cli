//go:build unix

package serial

import (
	"errors"
	"os"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

const maxResetDrainDuration = 25 * time.Millisecond

// rawFilePort adapts a raw character device *os.File (such as /dev/tty.hsm*) to serialPort.
type rawFilePort struct {
	file            *os.File
	readTimeout     atomic.Int64
	disableDeadline bool
}

func isRawDeviceFallbackErr(err error) bool {
	return errors.Is(err, unix.ENOTTY)
}

func openRawPort(portPath string) (serialPort, error) {
	f, err := os.OpenFile(portPath, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return &rawFilePort{file: f}, nil
}

func (r *rawFilePort) SetReadTimeout(t time.Duration) error {
	r.readTimeout.Store(int64(t))
	return nil
}

func (r *rawFilePort) Read(p []byte) (int, error) {
	if r.file == nil {
		return 0, errors.New("raw port is closed")
	}

	timeout := time.Duration(r.readTimeout.Load())
	if !r.disableDeadline {
		var deadline time.Time
		if timeout > 0 {
			deadline = time.Now().Add(timeout)
		} else {
			deadline = time.Now()
		}
		if err := r.file.SetReadDeadline(deadline); err == nil {
			n, readErr := r.file.Read(p)
			_ = r.file.SetReadDeadline(time.Time{})
			if errors.Is(readErr, os.ErrDeadlineExceeded) {
				return 0, nil
			}
			return n, readErr
		} else if !errors.Is(err, os.ErrNoDeadline) {
			return 0, err
		}
	}

	// Fallback when the underlying character device does not support Go's SetReadDeadline.
	fd, err := r.fd()
	if err != nil {
		return 0, err
	}
	ready, err := pollReadable(fd, timeout)
	if err != nil {
		return 0, err
	}
	if !ready {
		return 0, nil
	}

	n, err := r.file.Read(p)
	if errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.EWOULDBLOCK) {
		return 0, nil
	}
	return n, err
}

func (r *rawFilePort) Write(p []byte) (int, error) {
	if r.file == nil {
		return 0, errors.New("raw port is closed")
	}
	return r.file.Write(p)
}

func (r *rawFilePort) ResetInputBuffer() error {
	if r.file == nil {
		return errors.New("raw port is closed")
	}

	deadline := time.Now().Add(maxResetDrainDuration)
	buf := make([]byte, 256)
	fd, err := r.fd()
	if err != nil {
		return err
	}

	for time.Now().Before(deadline) {
		ready, err := pollReadable(fd, 0)
		if err != nil {
			return err
		}
		if !ready {
			return nil
		}

		n, readErr := r.file.Read(buf)
		if errors.Is(readErr, unix.EAGAIN) || errors.Is(readErr, unix.EWOULDBLOCK) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
		if n <= 0 {
			return nil
		}
	}
	return nil
}

func (r *rawFilePort) Close() error {
	if r.file == nil {
		return nil
	}
	err := r.file.Close()
	r.file = nil
	return err
}

func (r *rawFilePort) fd() (int, error) {
	rawConn, err := r.file.SyscallConn()
	if err != nil {
		return -1, err
	}
	var fd int
	if ctrlErr := rawConn.Control(func(f uintptr) {
		fd = int(f)
	}); ctrlErr != nil {
		return -1, ctrlErr
	}
	return fd, nil
}

func pollReadable(fd int, timeout time.Duration) (bool, error) {
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}

	fds := []unix.PollFd{{
		Fd:     int32(fd),
		Events: unix.POLLIN,
	}}

	for {
		timeoutMs := 0
		if timeout > 0 {
			rem := time.Until(deadline)
			if rem <= 0 {
				return false, nil
			}
			timeoutMs = int(rem.Milliseconds())
			if timeoutMs == 0 {
				timeoutMs = 1
			}
		}

		n, err := unix.Poll(fds, timeoutMs)
		if errors.Is(err, unix.EINTR) {
			if timeout <= 0 {
				return false, nil
			}
			continue
		}
		if err != nil {
			return false, err
		}
		if n == 0 {
			return false, nil
		}
		if fds[0].Revents&(unix.POLLIN|unix.POLLHUP|unix.POLLERR) != 0 {
			return true, nil
		}
		return false, nil
	}
}
