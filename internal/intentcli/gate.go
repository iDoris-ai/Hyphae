package intentcli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/iDoris-ai/hyphae/internal/common"
)

// gateOut is where the human gate prints: stdout in human mode, stderr in
// --json mode so stdout stays a pure JSON envelope.
var gateOut io.Writer = os.Stdout

// errNeedHuman is returned when a human-gated step runs without an
// interactive terminal (README decision 6, trial version of the passkey gate).
var errNeedHuman = errors.New("this step needs a person at an interactive terminal")

// Terminal detection and line input are package variables so tests can inject
// a fake terminal. No flag can skip the gate.
var (
	stdinIsTTY   = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
	stdoutIsTTY  = func() bool { return term.IsTerminal(int(os.Stdout.Fd())) }
	gateReader   = bufio.NewReader(os.Stdin)
	readGateLine = func() (string, error) { return gateReader.ReadString('\n') }
)

// humanGate prints the full human-readable summary via show at an interactive
// terminal, then requires the exact line "yes" followed by one line per
// must-ack code. It returns the acknowledged codes. In --json mode it still
// requires a TTY; without one it fails with errNeedHuman (user_error).
func humanGate(show func(), mustAck []string) ([]string, error) {
	if !stdinIsTTY() || !stdoutIsTTY() {
		return nil, common.NewExitError(common.ErrCodeUser, errNeedHuman)
	}
	show()
	fmt.Fprint(gateOut, "type exactly `yes` to proceed: ")
	line, err := readGateLine()
	if err != nil {
		return nil, common.NewExitError(common.ErrCodeUser, fmt.Errorf("reading answer: %w", err))
	}
	if strings.TrimSpace(line) != "yes" {
		return nil, common.NewExitError(common.ErrCodeUser, errors.New("not answered with yes; nothing was sent"))
	}
	acked := make([]string, 0, len(mustAck))
	for _, code := range mustAck {
		fmt.Fprintf(gateOut, "danger warning %q — type the code to acknowledge it: ", code)
		line, err = readGateLine()
		if err != nil {
			return nil, common.NewExitError(common.ErrCodeUser, fmt.Errorf("reading acknowledgement: %w", err))
		}
		if strings.TrimSpace(line) != code {
			return nil, common.NewExitError(common.ErrCodeUser, fmt.Errorf("warning %q not acknowledged; nothing was sent", code))
		}
		acked = append(acked, code)
	}
	return acked, nil
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}
