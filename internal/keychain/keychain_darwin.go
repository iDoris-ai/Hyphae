//go:build darwin

package keychain

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	securityTool = "/usr/bin/security"
	// errItemNotFound is the exit status of `security` for errSecItemNotFound.
	errItemNotFound = 44
)

// timeout bounds each `security` run. A run that would need a GUI prompt
// (for example when no login keychain is reachable) is killed instead of
// hanging; the caller then stays locked. Short, so a stop during the
// automatic unlock still fits serve's shutdown budget.
var timeout = 2 * time.Second

var validAccount = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

type login struct{}

func platformStore() Store { return login{} }

func (login) Get(account string) (string, error) {
	var out bytes.Buffer
	err := run(account, &out, nil, "find-generic-password", "-s", Service, "-a", account, "-w")
	if err != nil {
		return "", err
	}
	return decode(strings.TrimSuffix(out.String(), "\n"))
}

// Set sends the add command on stdin to `security -i`, so the password never
// appears in any process's argv or environment.
func (login) Set(account, password string) error {
	cmd := fmt.Sprintf("add-generic-password -U -s %s -a %s -X %s\n", Service, account, hex.EncodeToString([]byte(encode(password))))
	return run(account, nil, strings.NewReader(cmd), "-i")
}

func (login) delete(account string) error {
	return run(account, nil, nil, "delete-generic-password", "-s", Service, "-a", account)
}

// run executes security with a minimal environment. HOME is left unset on
// purpose: security then finds the login keychain through the user database.
// A scrubbed HOME pointing elsewhere makes it look for a keychain there and
// raise a GUI dialog. Output is never put in errors (it may echo input).
func run(account string, stdout *bytes.Buffer, stdin *strings.Reader, args ...string) error {
	if !validAccount.MatchString(account) {
		return errors.New("invalid keychain account")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, securityTool, args...)
	c.Env = []string{"PATH=/usr/bin:/bin"}
	c.WaitDelay = time.Second
	if stdout != nil {
		c.Stdout = stdout
	}
	if stdin != nil {
		c.Stdin = stdin
	}
	err := c.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return fmt.Errorf("keychain did not answer within %s (it may be waiting for a prompt)", timeout)
	case errors.As(err, &exit) && exit.ExitCode() == errItemNotFound:
		return ErrNotFound
	case errors.As(err, &exit):
		return fmt.Errorf("keychain access failed (security exit status %d)", exit.ExitCode())
	default:
		return errors.New("keychain access failed: could not run " + securityTool)
	}
}
