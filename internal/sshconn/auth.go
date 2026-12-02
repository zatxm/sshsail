package sshconn

import (
	"errors"
	"fmt"
	"slices"

	"golang.org/x/crypto/ssh"
)

const maxPasswordAttempts = 3
const maxQuestions = 8

// An exchange belongs to one hop. The SSH handshake invokes its callbacks
// serially, even when the server splits login into several factors.
type authExchange struct {
	conn   *Conn
	rounds int
}

func (a *authExchange) configure(endpoint Endpoint, policy Authentication, config *ssh.ClientConfig) {
	methods := policy.Methods
	if methods == 0 {
		methods = AuthAll
	}
	var keys ssh.AuthMethod
	if methods&AuthPublicKey != 0 {
		keys = ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			a.conn.method("publickey")
			return a.conn.identities(policy)
		})
	}
	// If a key is mandatory, put it before every other factor. Follow the
	// server's permitted methods only once it acknowledges that factor.
	if policy.RequirePublicKey {
		config.AuthCallback = func(state *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
			if slices.Contains(state.PartialSuccessMethods, "publickey") {
				return nil, nil
			}
			if keys != nil && slices.Contains(state.AllowedMethods, "publickey") &&
				!slices.Contains(state.TriedMethods, "publickey") {
				return keys, nil
			}
			return nil, fmt.Errorf("%w: the server did not accept a public key", ErrAuthFailed)
		}
	}
	var offered [4]ssh.AuthMethod
	config.Auth = offered[:0]
	if methods&AuthKerberos != 0 {
		config.Auth = append(config.Auth, a.conn.kerberosAuth(endpoint.Host))
	}
	if keys != nil {
		config.Auth = append(config.Auth, keys)
	}
	if methods&AuthKeyboardInteractive != 0 {
		config.Auth = append(config.Auth, ssh.RetryableAuthMethod(ssh.KeyboardInteractive(a.challenge), maxPasswordAttempts))
	}
	if methods&AuthPassword != 0 {
		config.Auth = append(config.Auth, ssh.RetryableAuthMethod(ssh.PasswordCallback(a.password), maxPasswordAttempts))
	}
}

// Kerberos, key signing and password callbacks mark the last method used.
// Only the handshake goroutine reads or writes this field.
func (conn *Conn) method(name string) { conn.lastMethod = name }

func (a *authExchange) password() (string, error) {
	a.conn.method("password")
	values, err := a.responses([]Question{{Secret: true}})
	if err != nil {
		return "", err
	}
	return values[0], nil
}

func (a *authExchange) challenge(_, _ string, questions []string, echo []bool) ([]string, error) {
	count := len(questions)
	if count != len(echo) || count > maxQuestions {
		return nil, fmt.Errorf("sshconn: unsupported keyboard-interactive round (%d questions, %d echo flags)", count, len(echo))
	}
	// Some PAM servers send an informational round with no fields. That
	// can also be the final keyboard-interactive round of a key login.
	a.conn.method("keyboard-interactive")
	if count == 0 {
		return nil, nil
	}
	fields := make([]Question, count)
	for i := range fields {
		fields[i] = Question{Text: questions[i], Secret: !echo[i]}
	}
	return a.responses(fields)
}

func (a *authExchange) responses(questions []Question) ([]string, error) {
	if a.rounds == maxPasswordAttempts {
		return nil, fmt.Errorf("%w: password prompts exhausted", ErrAuthFailed)
	}
	a.rounds++
	answer, err := a.conn.ask(PhasePasswordPrompt, func(s *Status) {
		s.Attempt, s.Questions = a.rounds, questions
	})
	if err != nil {
		return nil, err
	}
	if !answer.accept {
		return nil, ErrCanceled
	}
	if len(answer.answers) != len(questions) {
		return nil, errors.New("sshconn: one answer is required for each question")
	}
	a.conn.resumeAuthentication()
	return answer.answers, nil
}

func (conn *Conn) resumeAuthentication() {
	conn.update(func(s *Status) {
		s.Phase = PhaseAuthenticating
		s.Questions = nil
		s.IdentityPath = ""
	})
}
