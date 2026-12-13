//go:build linux || darwin

package main

import (
	"fmt"
	"golang.org/x/sys/unix"
	"os"
)

func readSecret(prompt string) ([]byte, error) {
	fd := int(os.Stdin.Fd())
	term, err := unix.IoctlGetTermios(fd, getTerm)
	if err != nil {
		return nil, fmt.Errorf("use a terminal or --backup-password-file: %w", err)
	}
	original := *term
	term.Lflag &^= unix.ECHO
	if err = unix.IoctlSetTermios(fd, setTerm, term); err != nil {
		return nil, err
	}
	defer unix.IoctlSetTermios(fd, setTerm, &original)
	return readLine(prompt)
}
