package vz

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mlvea/darwin-node/internal/safepath"
)

const (
	// SerialLogMaxBytes is the size of the live serial log before it rotates.
	SerialLogMaxBytes = 16 << 20
	serialLogName     = "serial.log"
	// virtioSerialDevice is the Virtualization.framework v3 class the
	// darwin attach builds. The real guest attach is hardware-pending.
	virtioSerialDevice = "VZVirtioConsoleDeviceSerialPortConfiguration"
)

// SerialLogConfig is the host file a VM's virtio console is copied into.
type SerialLogConfig struct {
	Path     string
	Mode     os.FileMode
	MaxBytes int64
	Device   string
}

// SerialLogConfigFor is the per-pod serial log: <pod dir>/serial.log,
// mode 0600, capped at 16 MiB.
func SerialLogConfigFor(podDir string) SerialLogConfig {
	return SerialLogConfig{
		Path:     filepath.Join(podDir, serialLogName),
		Mode:     0o600,
		MaxBytes: SerialLogMaxBytes,
		Device:   virtioSerialDevice,
	}
}

// Validate rejects a log that would be world-readable, unbounded, or not
// the per-pod serial.log path.
func (c SerialLogConfig) Validate() error {
	if c.Path == "" || filepath.Base(c.Path) != serialLogName {
		return errors.New("serial log path must be <pod dir>/serial.log")
	}
	if c.Mode.Perm() != 0o600 {
		return fmt.Errorf("serial log mode %o, want 0600", c.Mode.Perm())
	}
	if c.MaxBytes <= 0 {
		return errors.New("serial log cap must be positive")
	}
	if c.Device != virtioSerialDevice {
		return fmt.Errorf("serial device %q, want %s", c.Device, virtioSerialDevice)
	}
	return nil
}

// SerialLog is a size-capped serial.log. One rotated generation is kept
// as serial.log.1. The writer stores only the bytes it is given.
type SerialLog struct {
	cfg SerialLogConfig
	mu  sync.Mutex
	f   *os.File
	n   int64
}

// OpenSerialLog creates or appends the log at cfg.Path with mode 0600.
func OpenSerialLog(cfg SerialLogConfig) (*SerialLog, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := safepath.MkdirAll(filepath.Dir(cfg.Path), 0o700); err != nil {
		return nil, err
	}
	f, err := safepath.OpenAppend(cfg.Path, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &SerialLog{cfg: cfg, f: f, n: st.Size()}, nil
}

func (s *SerialLog) Write(p []byte) (int, error) {
	if s == nil {
		return 0, errors.New("nil serial log")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	written := 0
	for len(p) > 0 {
		if s.n >= s.cfg.MaxBytes {
			if err := s.rotateLocked(); err != nil {
				return written, err
			}
		}
		room := s.cfg.MaxBytes - s.n
		chunk := p
		if int64(len(chunk)) > room {
			chunk = p[:room]
		}
		n, err := s.f.Write(chunk)
		s.n += int64(n)
		written += n
		p = p[n:]
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}

func (s *SerialLog) rotateLocked() error {
	if err := s.f.Close(); err != nil {
		return err
	}
	backup := s.cfg.Path + ".1"
	_ = os.Remove(backup)
	if err := os.Rename(s.cfg.Path, backup); err != nil {
		return err
	}
	if err := os.Chmod(backup, 0o600); err != nil {
		return err
	}
	f, err := safepath.OpenFile(s.cfg.Path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	s.f = f
	s.n = 0
	return nil
}

// Close flushes and closes the live file.
func (s *SerialLog) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil {
		return nil
	}
	err := s.f.Close()
	s.f = nil
	return err
}

// serialPump copies guest console bytes into a rotating serial log.
// guestOut is the pipe end the virtual machine writes. Closing it ends
// the copy.
type serialPump struct {
	log       *SerialLog
	guestOut  *os.File
	hostRead  *os.File
	devNull   *os.File
	done      chan struct{}
	once      sync.Once
	err       error
	closeWait time.Duration
}

func startSerialCopy(log *SerialLog, hostRead, guestOut, devNull *os.File) *serialPump {
	p := &serialPump{
		log:      log,
		hostRead: hostRead,
		guestOut: guestOut,
		devNull:  devNull,
		done:     make(chan struct{}),
	}
	go func() {
		defer close(p.done)
		buf := make([]byte, 32<<10)
		for {
			n, err := hostRead.Read(buf)
			if n > 0 {
				_, _ = log.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	return p
}

// Close stops the copy and closes the log. A second call is a no-op.
func (p *serialPump) Close() error {
	if p == nil {
		return nil
	}
	p.once.Do(func() {
		if p.guestOut != nil {
			p.err = p.guestOut.Close()
		}
		if p.done != nil {
			// Closing our write end unblocks the copy when it is the last
			// writer. Virtualization.framework can keep its own descriptor.
			// Closing the read end then is what lets Stop return.
			wait := p.closeWait
			if wait <= 0 {
				wait = 2 * time.Second
			}
			timer := time.NewTimer(wait)
			select {
			case <-p.done:
				timer.Stop()
			case <-timer.C:
				if p.hostRead != nil {
					_ = p.hostRead.Close()
					p.hostRead = nil
				}
				<-p.done
			}
		}
		if p.hostRead != nil {
			if err := p.hostRead.Close(); p.err == nil {
				p.err = err
			}
		}
		if p.devNull != nil {
			if err := p.devNull.Close(); p.err == nil {
				p.err = err
			}
		}
		if p.log != nil {
			if err := p.log.Close(); p.err == nil {
				p.err = err
			}
		}
	})
	return p.err
}
