package sshconn

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/windows"
)

const KerberosAvailable = true

const (
	outboundCredentials         = 2
	nativeRepresentation        = 16
	requestMutualIntegrity      = 0x02 | 0x0100 | 0x10000
	inputData                   = 1
	contextToken                = 2
	contextSizes                = 0
	securityContinue            = 0x00090312
	securityComplete            = 0x00090313
	securityCompleteAndContinue = 0x00090314
)

var (
	sspi               = windows.NewLazySystemDLL("secur32.dll")
	credentialsFor     = sspi.NewProc("AcquireCredentialsHandleW")
	disposeCredentials = sspi.NewProc("FreeCredentialsHandle")
	buildContext       = sspi.NewProc("InitializeSecurityContextW")
	completeContext    = sspi.NewProc("CompleteAuthToken")
	disposeContext     = sspi.NewProc("DeleteSecurityContext")
	disposeToken       = sspi.NewProc("FreeContextBuffer")
	describeContext    = sspi.NewProc("QueryContextAttributesW")
	signContext        = sspi.NewProc("MakeSignature")
)

type securityHandle [2]uintptr

type securityBuffer struct {
	size, kind uint32
	data       *byte
}

type bufferSequence struct {
	version, count uint32
	first          *securityBuffer
}

type windowsKerberos struct {
	owner                       *Conn
	credentials, context        securityHandle
	target                      *uint16
	signatureSize               uint32
	credentialOpen, contextOpen bool

	// SSPI descriptors store pointers to these buffers across the syscall.
	input, output      securityBuffer
	incoming, outgoing bufferSequence
	signature          [2]securityBuffer
	signing            bufferSequence
	expires            int64
	attributes         uint32
}

func (conn *Conn) kerberosAuth(host string) ssh.AuthMethod {
	return ssh.GSSAPIWithMICAuthMethod(&windowsKerberos{owner: conn}, host)
}

func (k *windowsKerberos) InitSecContext(service string, token []byte, _ bool) ([]byte, bool, error) {
	k.owner.method("gssapi-with-mic")
	if uint64(len(token)) > uint64(^uint32(0)) {
		return nil, false, errors.New("Kerberos token length exceeds SSPI limits")
	}
	if !k.credentialOpen {
		host := strings.TrimPrefix(service, "host@")
		spn, err := windows.UTF16PtrFromString("host/" + host)
		if err != nil {
			return nil, false, err
		}
		k.target = spn
		pkg, _ := windows.UTF16PtrFromString("Kerberos")
		status, _, _ := credentialsFor.Call(
			0, uintptr(unsafe.Pointer(pkg)), outboundCredentials, 0, 0, 0, 0,
			uintptr(unsafe.Pointer(&k.credentials)), uintptr(unsafe.Pointer(&k.expires)),
		)
		if err := kerberosStatus("acquire credentials", status); err != nil {
			return nil, false, err
		}
		k.credentialOpen = true
	}
	var previous *securityHandle
	if k.contextOpen {
		previous = &k.context
	}
	var incoming *bufferSequence
	if len(token) > 0 {
		k.input = makeSecurityBuffer(token, contextToken)
		k.incoming = bufferSequence{count: 1, first: &k.input}
		incoming = &k.incoming
	}
	k.output = securityBuffer{kind: contextToken}
	k.outgoing = bufferSequence{count: 1, first: &k.output}
	status, _, _ := buildContext.Call(
		uintptr(unsafe.Pointer(&k.credentials)), uintptr(unsafe.Pointer(previous)),
		uintptr(unsafe.Pointer(k.target)), requestMutualIntegrity, 0, nativeRepresentation,
		uintptr(unsafe.Pointer(incoming)), 0, uintptr(unsafe.Pointer(&k.context)),
		uintptr(unsafe.Pointer(&k.outgoing)), uintptr(unsafe.Pointer(&k.attributes)),
		uintptr(unsafe.Pointer(&k.expires)),
	)
	runtime.KeepAlive(token)
	k.input = securityBuffer{}
	code := uint32(status)
	switch code {
	case 0, securityContinue, securityComplete, securityCompleteAndContinue:
		k.contextOpen = true
	}
	defer func() {
		if k.output.data != nil {
			_, _, _ = disposeToken.Call(uintptr(unsafe.Pointer(k.output.data)))
		}
		k.output = securityBuffer{}
	}()
	if code == securityComplete || code == securityCompleteAndContinue {
		result, _, _ := completeContext.Call(uintptr(unsafe.Pointer(&k.context)), uintptr(unsafe.Pointer(&k.outgoing)))
		if err := kerberosStatus("complete token", result); err != nil {
			return nil, false, err
		}
	} else if code != securityContinue {
		if err := kerberosStatus("initialize context", status); err != nil {
			return nil, false, err
		}
	}
	return bytes.Clone(unsafe.Slice(k.output.data, int(k.output.size))), code == securityContinue || code == securityCompleteAndContinue, nil
}

func (k *windowsKerberos) GetMIC(message []byte) ([]byte, error) {
	if !k.contextOpen || uint64(len(message)) > uint64(^uint32(0)) {
		return nil, errors.New("Kerberos signature has no context or an invalid message size")
	}
	if k.signatureSize == 0 {
		var sizes [4]uint32 // token, signature, block, trailer
		status, _, _ := describeContext.Call(uintptr(unsafe.Pointer(&k.context)), contextSizes, uintptr(unsafe.Pointer(&sizes)))
		if err := kerberosStatus("read signature size", status); err != nil {
			return nil, err
		}
		k.signatureSize = sizes[1]
		if k.signatureSize == 0 {
			return nil, errors.New("Kerberos context does not support integrity")
		}
	}
	token := make([]byte, k.signatureSize)
	k.signature = [2]securityBuffer{makeSecurityBuffer(message, inputData), makeSecurityBuffer(token, contextToken)}
	k.signing = bufferSequence{count: 2, first: &k.signature[0]}
	status, _, _ := signContext.Call(uintptr(unsafe.Pointer(&k.context)), 0, uintptr(unsafe.Pointer(&k.signing)), 0)
	runtime.KeepAlive(message)
	n := k.signature[1].size
	k.signature = [2]securityBuffer{}
	if err := kerberosStatus("sign authentication proof", status); err != nil {
		return nil, err
	}
	if n > uint32(len(token)) {
		return nil, errors.New("Kerberos returned an invalid signature size")
	}
	return token[:n], nil
}

func (k *windowsKerberos) DeleteSecContext() error {
	var result error
	if k.contextOpen {
		k.contextOpen = false
		status, _, _ := disposeContext.Call(uintptr(unsafe.Pointer(&k.context)))
		result = kerberosStatus("release context", status)
		k.signatureSize = 0
	}
	if k.credentialOpen {
		k.credentialOpen = false
		status, _, _ := disposeCredentials.Call(uintptr(unsafe.Pointer(&k.credentials)))
		result = errors.Join(result, kerberosStatus("release credentials", status))
	}
	return result
}

func makeSecurityBuffer(data []byte, kind uint32) securityBuffer {
	return securityBuffer{size: uint32(len(data)), kind: kind, data: unsafe.SliceData(data)}
}

func kerberosStatus(operation string, status uintptr) error {
	if code := uint32(status); code != 0 {
		return fmt.Errorf("Kerberos %s: %w", operation, windows.Errno(code))
	}
	return nil
}
