package intentcli

import (
	"os"
	"time"

	"fiatjaf.com/nostr"
	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// Cmd is the `hyphae intent` command group. EXPERIMENTAL: the intent protocol
// v2 trial wire (kind 30078, c=hyphae-intent) is not compatibility-promised.
var Cmd = NewCmd()

// NewCmd builds a fresh tree: flags keep parsed values between in-process runs.
func NewCmd() *cli.Command {
	return &cli.Command{
		Name:  "intent",
		Usage: "EXPERIMENTAL intent protocol v2 (trial): publish intents, negotiate sessions, confirm, reveal",
		Commands: []*cli.Command{
			publishCmd(), findCmd(), respondCmd(), discloseCmd(), proposeCmd(), acceptCmd(), declineCmd(), withdrawCmd(), syncCmd(), showCmd(), confirmCmd(), listCmd(),
		},
	}
}

func baseFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "as", Aliases: []string{"a"}, Usage: "Your nickname", Required: true},
		&cli.StringSliceFlag{Name: "relay", Aliases: []string{"r"}, Usage: "Relay URLs"},
		&cli.BoolFlag{Name: "password-stdin", Usage: "Read the keystore password from stdin"},
	}
}

// Relay I/O and the clock are package variables so tests can inject an
// in-memory relay and a fixed clock.
var (
	publishFn = Publish
	fetchFn   = Fetch
	nowFn     = func() int64 { return time.Now().Unix() }
)

// env is what every intent command needs: identity, secret key, relays.
type env struct {
	jsonMode bool
	meHex    string
	skHex    string
	sk       nostr.SecretKey // the store key; zero when the command needs no secret
	relays   []string
	ks       *types.KeyStore
}

func openEnv(c *cli.Command) (*env, error) { return openEnvWith(c, true) }

// openEnvWith skips unlocking the secret key when needSecret is false (find
// only reads public cards).
func openEnvWith(c *cli.Command, needSecret bool) (*env, error) {
	jsonMode := common.JSONMode(c)
	ks, err := identity.LoadKeyStoreForCommand(identity.KeyStoreCommandOptions{
		JSONMode: jsonMode, RequireSecret: needSecret, PasswordStdin: c.Bool("password-stdin"), Stdin: os.Stdin,
	})
	if err != nil {
		return nil, err
	}
	nick := c.String("as")
	me, err := identity.GetIdentity(ks, nick)
	if err != nil {
		return nil, err
	}
	skHex, skKey := "", nostr.SecretKey{}
	if needSecret {
		sk, err := identity.GetSecretKey(ks, nick)
		if err != nil {
			return nil, err
		}
		skHex, skKey = sk.Hex(), sk
	}
	pk, err := common.ParsePublicKey(me.Npub)
	if err != nil {
		return nil, common.NewExitError(common.ErrCodeInvalidKey, err)
	}
	relays, err := common.ResolveRelays(c)
	if err != nil {
		return nil, err
	}
	if jsonMode {
		gateOut = os.Stderr // keep stdout a pure JSON envelope
	} else {
		gateOut = os.Stdout
	}
	return &env{jsonMode: jsonMode, meHex: pk.Hex(), skHex: skHex, sk: skKey, relays: relays, ks: ks}, nil
}

func userErr(err error) error { return common.NewExitError(common.ErrCodeUser, err) }
func netErr(err error) error  { return common.NewExitError(common.ErrCodeNetwork, err) }
