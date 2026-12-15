//go:build !linux && !darwin && !windows

package main

import "errors"

var errServiceUnsupported = errors.New("service install supports Windows, macOS and Linux (systemd); run codex-transcribe directly on this system")

func serviceLayoutForUser() (serviceLayout, error)             { return serviceLayout{}, errServiceUnsupported }
func platformServiceConflict(serviceLayout) error              { return errServiceUnsupported }
func platformServiceInstalled(serviceLayout) bool              { return false }
func platformServiceInstall(serviceLayout, string, bool) error { return errServiceUnsupported }
func platformServiceUninstall(serviceLayout) error             { return errServiceUnsupported }
func platformServiceStart(serviceLayout) error                 { return errServiceUnsupported }
func platformServiceStop(serviceLayout) error                  { return errServiceUnsupported }
