//go:build !linux && !darwin && !windows

package sftpclient

func publishNew(source, dest string) error { return publishLink(source, dest) }
