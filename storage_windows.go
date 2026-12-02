package main

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

const storageKey = `Software\SshSail`

func selectedDataDirectory(_ string) (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, storageKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer key.Close()
	dir, _, err := key.GetStringValue("DataDir")
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	return dir, err
}

func saveDataDirectory(_, dir string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, storageKey, registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue("DataDir", dir)
}
