//go:build darwin && arm64

package vz

import (
	"fmt"
	"os"

	"github.com/Code-Hex/vz/v3"
)

// attachPodSerialLog opens <pod dir>/serial.log and attaches a virtio
// console (VZVirtioConsoleDeviceSerialPortConfiguration) whose guest
// output is copied into that file. The file is created mode 0600 and
// rotated at 16 MiB. Apple's VZFileSerialPortAttachment cannot rotate,
// so the host copies the file-handle stream.
//
// Confirming that a hung guest's boot bytes land in serial.log needs a
// signed Virtualization.framework process and a restore image. That
// check is hardware-pending.
func attachPodSerialLog(podDir string) (*serialPump, []*vz.VirtioConsoleDeviceSerialPortConfiguration, error) {
	cfg := SerialLogConfigFor(podDir)
	log, err := OpenSerialLog(cfg)
	if err != nil {
		return nil, nil, err
	}
	devNull, err := os.Open("/dev/null")
	if err != nil {
		_ = log.Close()
		return nil, nil, err
	}
	hostRead, guestOut, err := os.Pipe()
	if err != nil {
		_ = devNull.Close()
		_ = log.Close()
		return nil, nil, err
	}
	att, err := vz.NewFileHandleSerialPortAttachment(devNull, guestOut)
	if err != nil {
		_ = hostRead.Close()
		_ = guestOut.Close()
		_ = devNull.Close()
		_ = log.Close()
		return nil, nil, err
	}
	port, err := vz.NewVirtioConsoleDeviceSerialPortConfiguration(att)
	if err != nil {
		_ = hostRead.Close()
		_ = guestOut.Close()
		_ = devNull.Close()
		_ = log.Close()
		return nil, nil, fmt.Errorf("VZVirtioConsoleDeviceSerialPortConfiguration: %w", err)
	}
	pump := startSerialCopy(log, hostRead, guestOut, devNull)
	return pump, []*vz.VirtioConsoleDeviceSerialPortConfiguration{port}, nil
}
