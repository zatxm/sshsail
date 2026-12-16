package app

import "github.com/zalando/go-keyring"

const credentialsService = "io.github.zatxm.SshSail"

type credentialStore interface {
	Get(ref string) (string, error)
	Set(ref, value string) error
	Delete(ref string) error
}

var credentials credentialStore = systemCredentials{}

type systemCredentials struct{}

func (systemCredentials) Get(ref string) (string, error) {
	return keyring.Get(credentialsService, ref)
}

func (systemCredentials) Set(ref, value string) error {
	return keyring.Set(credentialsService, ref, value)
}

func (systemCredentials) Delete(ref string) error {
	return keyring.Delete(credentialsService, ref)
}
