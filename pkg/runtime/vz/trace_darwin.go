//go:build darwin && arm64

package vz

import (
	"errors"
	"strings"
	"sync"

	vzapi "github.com/Code-Hex/vz/v3"
)

// observe records one Virtualization.framework call. A recorder failure
// stays inside the recorder: fn's error is the one the caller sees.
// completion_handler is written after the state_change notifications
// this process observed. That order is best-effort; the framework's
// real interleaving is hardware-pending and is not labeled here.
func (m *machine) observe(action string, fn func() error) error {
	if fn == nil {
		return nil
	}
	if m == nil || m.trace == nil || m.vm == nil {
		return fn()
	}
	return m.trace.observeVM(m.vm, action, fn)
}

func (t *Trace) observeVM(vm *vzapi.VirtualMachine, action string, fn func() error) (err error) {
	if t == nil || vm == nil {
		if fn != nil {
			return fn()
		}
		return nil
	}
	pre := vzStateName(vm.State())
	ch := vm.StateChangedNotify()
	var mu sync.Mutex
	var states []string
	var cbs []TraceCallback
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case st, ok := <-ch:
				if !ok {
					return
				}
				name := vzStateName(st)
				mu.Lock()
				states = append(states, name)
				cbs = append(cbs, TraceCallback{Kind: "state_change", State: name})
				mu.Unlock()
			}
		}
	}()
	defer func() {
		close(stop)
		wg.Wait()
		for _, name := range drainVZStates(ch) {
			states = append(states, name)
			cbs = append(cbs, TraceCallback{Kind: "state_change", State: name})
		}
		done := TraceCallback{Kind: "completion_handler"}
		var terr TraceErr
		if err != nil {
			terr = classifyFrameworkErr(err)
			done.Err = &terr
		}
		cbs = append(cbs, done)
		_ = t.Transition(TraceStep{
			PreState:     pre,
			Action:       action,
			Intermediate: append([]string(nil), states...),
			PostState:    vzStateName(vm.State()),
			Callbacks:    cbs,
		})
		if err != nil && terr.Domain != "" && terr.Code != 0 {
			_ = t.Rejected(pre, action, terr.Domain, terr.Code, terr.Errno, terr.Name)
		}
	}()
	if fn == nil {
		return nil
	}
	err = fn()
	return err
}

func drainVZStates(ch <-chan vzapi.VirtualMachineState) []string {
	var out []string
	for {
		select {
		case st, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, vzStateName(st))
		default:
			return out
		}
	}
}

func vzStateName(s vzapi.VirtualMachineState) string {
	return strings.TrimPrefix(s.String(), "VirtualMachineState")
}

func classifyFrameworkErr(err error) TraceErr {
	var ns *vzapi.NSError
	if errors.As(err, &ns) && ns != nil {
		te := TraceErr{
			Domain: ns.Domain,
			Code:   ns.Code,
			Errno:  posixErrno(ns.UserInfo),
		}
		if ns.Domain == "VZErrorDomain" {
			name := vzapi.ErrorCode(ns.Code).String()
			if !strings.HasPrefix(name, "ErrorCode(") {
				te.Name = "VZ" + name
			}
		}
		return te
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	return TraceErr{Domain: "darwin-node", Code: 1, Name: msg}
}
