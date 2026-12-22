//go:build !windows && !linux

package service

import (
	"errors"

	"vbxd"
)

var errUnsupported = errors.New("Dienstintegration wird auf dieser Plattform nicht unterstützt")

func Install(*vbxd.Config, string, InstallOptions) error { return errUnsupported }
func Uninstall(string) error                             { return errUnsupported }
func Start(string) error                                 { return errUnsupported }
func Stop(string) error                                  { return errUnsupported }
func Pause(string) error                                 { return errUnsupported }
func Continue(string) error                              { return errUnsupported }
func Status(string) (string, error)                      { return "", errUnsupported }
func Run(string, string) error                           { return errUnsupported }
