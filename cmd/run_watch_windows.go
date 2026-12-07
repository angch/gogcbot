//go:build windows

package cmd

import (
	"fmt"
	"os"
)

func acquireRunLock(_ string) (func(), error) {
	return func() {}, nil
}

func notifyHup() (chan os.Signal, func()) {
	return make(chan os.Signal, 1), func() {}
}

func reexecSelf(_ string) error {
	return fmt.Errorf("in-place exec restart is not supported on Windows; use OS service manager")
}
