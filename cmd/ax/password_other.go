//go:build !linux && !darwin && !windows

package main

import "errors"

func readSecret(string) ([]byte, error) { return nil, errors.New("use --backup-password-file") }
