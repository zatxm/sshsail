//go:build linux || darwin

package sshconn

import (
	"bytes"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/crypto/ssh"
)

const KerberosAvailable = true

// RFC 2744: the buffer length is a size_t, while the OID length is uint32.
type gssBytes struct {
	length  uintptr
	address *byte
}

type gssObjectID struct {
	length   uint32
	elements *byte
}

var (
	kerberosDER    = [...]byte{0x2a, 0x86, 0x48, 0x86, 0xf7, 0x12, 1, 2, 2}
	hostServiceDER = [...]byte{0x2a, 0x86, 0x48, 0x86, 0xf7, 0x12, 1, 2, 1, 4}
	kerberosOID    = gssObjectID{uint32(len(kerberosDER)), &kerberosDER[0]}
	hostServiceOID = gssObjectID{uint32(len(hostServiceDER)), &hostServiceDER[0]}
	systemGSS      = sync.OnceValues(openSystemGSS)
)

type gssAPI struct {
	importName  func(*uint32, *gssBytes, *gssObjectID, *uintptr) uint32
	freeName    func(*uint32, *uintptr) uint32
	begin       func(*uint32, uintptr, *uintptr, uintptr, *gssObjectID, uint32, uint32, uintptr, *gssBytes, uintptr, *gssBytes, uintptr, uintptr) uint32
	mic         func(*uint32, uintptr, uint32, *gssBytes, *gssBytes) uint32
	freeContext func(*uint32, *uintptr, uintptr) uint32
	freeBuffer  func(*uint32, *gssBytes) uint32
	statusText  func(*uint32, uint32, int32, *gssObjectID, *uint32, *gssBytes) uint32
}

func openSystemGSS() (*gssAPI, error) {
	library, err := purego.Dlopen(kerberosLibrary, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return nil, fmt.Errorf("open Kerberos system library: %w", err)
	}
	api := new(gssAPI)
	for _, binding := range [...]struct {
		name   string
		target any
	}{
		{"gss_import_name", &api.importName},
		{"gss_release_name", &api.freeName},
		{"gss_init_sec_context", &api.begin},
		{"gss_get_mic", &api.mic},
		{"gss_delete_sec_context", &api.freeContext},
		{"gss_release_buffer", &api.freeBuffer},
		{"gss_display_status", &api.statusText},
	} {
		address, err := purego.Dlsym(library, binding.name)
		if err != nil {
			_ = purego.Dlclose(library)
			return nil, fmt.Errorf("load Kerberos %s: %w", binding.name, err)
		}
		purego.RegisterFunc(binding.target, address)
	}
	return api, nil
}

type gssLogin struct {
	owner            *Conn
	api              *gssAPI
	service, context uintptr
}

func (conn *Conn) kerberosAuth(host string) ssh.AuthMethod {
	return ssh.GSSAPIWithMICAuthMethod(&gssLogin{owner: conn}, host)
}

func (login *gssLogin) InitSecContext(target string, token []byte, _ bool) ([]byte, bool, error) {
	// Mutual authentication and integrity are requested without delegation.
	const flags = 0x02 | 0x20
	login.owner.method("gssapi-with-mic")
	if login.api == nil {
		var err error
		login.api, err = systemGSS()
		if err != nil {
			return nil, false, err
		}
	}
	api := login.api
	var minor uint32
	if login.service == 0 {
		name := []byte(target)
		wire := asGSSBytes(name)
		code := api.importName(&minor, &wire, &hostServiceOID, &login.service)
		runtime.KeepAlive(name)
		if code != 0 {
			return nil, false, api.failure("service name", code, minor)
		}
	}
	in := asGSSBytes(token)
	var out gssBytes
	code := api.begin(&minor, 0, &login.context, login.service, &kerberosOID, flags, 0, 0,
		&in, 0, &out, 0, 0)
	runtime.KeepAlive(token)
	defer api.release(out)
	if code&0xffff0000 != 0 {
		return nil, false, api.failure("security context", code, minor)
	}
	return cloneGSSBytes(out), code&1 != 0, nil
}

func (login *gssLogin) GetMIC(input []byte) ([]byte, error) {
	var minor uint32
	message := asGSSBytes(input)
	var output gssBytes
	code := login.api.mic(&minor, login.context, 0, &message, &output)
	runtime.KeepAlive(input)
	defer login.api.release(output)
	if code != 0 {
		return nil, login.api.failure("sign authentication proof", code, minor)
	}
	return cloneGSSBytes(output), nil
}

func (login *gssLogin) DeleteSecContext() error {
	if login.api == nil {
		return nil
	}
	var minor uint32
	var failure error
	if login.context != 0 {
		context := login.context
		login.context = 0
		if code := login.api.freeContext(&minor, &context, 0); code != 0 {
			failure = login.api.failure("release context", code, minor)
		}
	}
	if login.service != 0 {
		login.api.freeName(&minor, &login.service)
		login.service = 0
	}
	return failure
}

func asGSSBytes(data []byte) gssBytes {
	return gssBytes{uintptr(len(data)), unsafe.SliceData(data)}
}

func cloneGSSBytes(buffer gssBytes) []byte {
	return bytes.Clone(unsafe.Slice(buffer.address, int(buffer.length)))
}

func (api *gssAPI) release(buffer gssBytes) {
	if buffer.address != nil {
		var unused uint32
		api.freeBuffer(&unused, &buffer)
	}
}

func (api *gssAPI) failure(operation string, major, minor uint32) error {
	if minor != 0 {
		var unused, iterator uint32
		var message gssBytes
		const mechanismStatus = 2
		if api.statusText(&unused, minor, mechanismStatus, &kerberosOID, &iterator, &message) == 0 {
			defer api.release(message)
			text := unsafe.Slice(message.address, int(message.length))
			return fmt.Errorf("Kerberos %s: %s", operation, strings.TrimRight(string(text), "\x00"))
		}
	}
	return fmt.Errorf("Kerberos %s: GSS status %08x/%08x", operation, major, minor)
}
