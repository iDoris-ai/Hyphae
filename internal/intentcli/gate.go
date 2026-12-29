package intentcli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf16"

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
// a fake terminal. No flag can skip the gate. stdoutIsTTY checks the stream the
// gate prints to (gateOut: stderr in --json mode), so the summary is on screen.
var (
	stdinIsTTY  = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }
	stdoutIsTTY = func() bool {
		f, ok := gateOut.(*os.File)
		return ok && term.IsTerminal(int(f.Fd()))
	}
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
	if strings.TrimRight(line, "\r\n") != "yes" {
		return nil, common.NewExitError(common.ErrCodeUser, errors.New("not answered with yes; nothing was sent"))
	}
	acked := make([]string, 0, len(mustAck))
	for _, code := range mustAck {
		fmt.Fprintf(gateOut, "danger warning %q — type the code to acknowledge it: ", code)
		line, err = readGateLine()
		if err != nil {
			return nil, common.NewExitError(common.ErrCodeUser, fmt.Errorf("reading acknowledgement: %w", err))
		}
		if strings.TrimRight(line, "\r\n") != code {
			return nil, common.NewExitError(common.ErrCodeUser, fmt.Errorf("warning %q not acknowledged; nothing was sent", code))
		}
		acked = append(acked, code)
	}
	return acked, nil
}

// mustJSON renders v for a person. Peer text can carry invisible or
// bidi-control characters, so those are escaped as \uXXXX (01 §4.5).
func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return cleanText(fmt.Sprintf("%v", v))
	}
	var sb strings.Builder
	for _, r := range string(b) {
		if unicode.Is(unicode.Cf, r) || unicode.IsControl(r) { // json already escaped < 0x20
			for _, u := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&sb, "\\u%04x", u)
			}
		} else {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// cleanText drops control and invisible format characters from text shown to
// a person (01 §4.5).
func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}
