package groupchat

import (
	"database/sql"
	"errors"
	"fmt"
	"os"

	"fiatjaf.com/nostr"
	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/messaging"
	"github.com/iDoris-ai/hyphae/internal/storage"
	"github.com/iDoris-ai/hyphae/pkg/types"
	"github.com/urfave/cli/v3"
)

// controlFanoutRetries is the retry budget stored with each queued invite.
const controlFanoutRetries = 10

type groupIDView struct {
	GroupID string `json:"group_id"`
}

// acceptView is the accept result. State is "active" once every member has
// accepted and this device holds the activation, "pending" while it waits.
type acceptView struct {
	GroupID string `json:"group_id"`
	State   string `json:"state"`
}

type inviteListEntry struct {
	InviteID    string `json:"invite_id"`
	InviteeNpub string `json:"invitee_npub"`
	GroupID     string `json:"group_id"`
	State       string `json:"state"`
}

type cliSession struct {
	ks    *types.KeyStore
	sk    nostr.SecretKey
	me    string
	db    *sql.DB
	store *Store
}

// KeyLoader returns the keystore a group command acts on: the CLI reads it
// with its password prompt, hyphae serve passes the copy it holds.
type KeyLoader func() (*types.KeyStore, error)

func cliKeys(c *cli.Command) KeyLoader {
	return func() (*types.KeyStore, error) {
		return identity.LoadKeyStoreForCommand(identity.KeyStoreCommandOptions{
			JSONMode:      common.JSONMode(c),
			RequireSecret: true,
			PasswordStdin: c.Bool("password-stdin"),
			Stdin:         os.Stdin,
		})
	}
}

// openSessionAs acts as nickname, the default identity when empty. Reads pass
// secret false: a locked keystore then gives the stored public key; an open
// one (every CLI run) still derives it from the secret key.
func openSessionAs(load KeyLoader, nickname string, secret bool) (cliSession, error) {
	ks, err := load()
	if err != nil {
		return cliSession{}, err
	}
	var sk nostr.SecretKey
	var pk nostr.PubKey
	if secret || !ks.Encrypted || ks.MasterKey != nil {
		if sk, err = identity.GetSecretKey(ks, nickname); err == nil {
			pk = sk.Public()
		}
	} else {
		pk, err = identity.GetPublicKey(ks, nickname)
	}
	if err != nil {
		return cliSession{}, userInputError(err)
	}
	me, err := canonicalLocalNpub(common.EncodeNpub(pk))
	if err != nil {
		return cliSession{}, err
	}
	db, err := storage.OpenDB()
	if err != nil {
		return cliSession{}, err
	}
	store, err := NewStore(db)
	if err != nil {
		_ = db.Close()
		return cliSession{}, err
	}
	return cliSession{ks: ks, sk: sk, me: me, db: db, store: store}, nil
}

func secretForNpub(ks *types.KeyStore, npub string) (nostr.SecretKey, bool, error) {
	want, err := canonicalLocalNpub(npub)
	if err != nil {
		return nostr.SecretKey{}, false, err
	}
	for nickname, ident := range ks.Identities {
		if ident == nil || ident.Npub != want {
			continue
		}
		sk, err := identity.GetSecretKey(ks, nickname)
		if err != nil {
			return nostr.SecretKey{}, false, err
		}
		return sk, true, nil
	}
	return nostr.SecretKey{}, false, nil
}

func verifyDelivery(sender, recipient nostr.SecretKey, envelope Envelope) (VerifiedIncoming, nostr.Event, error) {
	plaintext, err := Encode(envelope)
	if err != nil {
		return VerifiedIncoming{}, nostr.Event{}, err
	}
	event, err := messaging.BuildAgentMessageEvent(sender, recipient.Public(), plaintext, nostr.Now())
	if err != nil {
		return VerifiedIncoming{}, nostr.Event{}, err
	}
	verified, err := VerifyIncoming(*event, recipient)
	if err != nil {
		return VerifiedIncoming{}, nostr.Event{}, err
	}
	return verified, *event, nil
}

func createGroupCommand(c *cli.Command) (groupIDView, error) {
	return Create(cliKeys(c), c.String("identity"), c.String("name"), c.StringSlice("invitee"))
}

// Create is `groupchat create`: it makes the group and invites invitees,
// handing co-located ones their invitation and queueing the rest.
func Create(load KeyLoader, nickname, name string, invitees []string) (groupIDView, error) {
	session, err := openSessionAs(load, nickname, true)
	if err != nil {
		return groupIDView{}, err
	}
	defer session.db.Close()
	// Inviting a stranger starts a conversation, so it passes the same stranger
	// gate as `agent msg` (docs/search/discover-friends.md rule 5). Validate
	// first, so a bad name or roster spends no quota, and gate the canonical,
	// de-duplicated invitees as one batch.
	canonical, err := session.store.ValidateGroup(name, session.me, invitees)
	if err != nil {
		return groupIDView{}, err
	}
	if err := messaging.ReserveStrangerSends(session.ks, session.me, canonical); err != nil {
		return groupIDView{}, err
	}
	draft, err := session.store.CreateGroup(name, session.me, invitees)
	if err != nil {
		return groupIDView{}, err
	}
	for _, invitation := range draft.Invitations {
		recipientSK, found, err := secretForNpub(session.ks, invitation.InviteeNpub)
		if err != nil {
			return groupIDView{}, err
		}
		if !found {
			// The invitee lives on another device: queue the signed invite for
			// the outbox so the daemon delivers it through the relay.
			if _, err := session.store.PrepareControlFanout(session.sk, invitation, 0, controlFanoutRetries); err != nil {
				return groupIDView{}, fmt.Errorf("group %s was created but queueing the invite for %s failed: %w", draft.Group.ID, invitation.InviteeNpub, err)
			}
			continue
		}
		verified, _, err := verifyDelivery(session.sk, recipientSK, invitation)
		if err != nil {
			return groupIDView{}, err
		}
		if _, err := session.store.ReceiveInvite(verified); err != nil {
			return groupIDView{}, err
		}
	}
	return groupIDView{GroupID: draft.Group.ID}, nil
}

func (s *Store) listInvites(localNpub, groupID string) ([]inviteListEntry, error) {
	if _, err := s.GetGroup(localNpub, groupID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT invite_id, invitee_npub, group_id, state FROM groupchat_invites WHERE local_npub = ? AND group_id = ? ORDER BY invitee_npub, invite_id`, localNpub, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []inviteListEntry{}
	for rows.Next() {
		var entry inviteListEntry
		if err := rows.Scan(&entry.InviteID, &entry.InviteeNpub, &entry.GroupID, &entry.State); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

type invitesView struct {
	Invites []inviteListEntry `json:"invites"`
}

func listInvitesCommand(c *cli.Command) ([]inviteListEntry, error) {
	view, err := Invites(cliKeys(c), c.String("identity"), c.String("group"))
	return view.Invites, err
}

// Invites is `groupchat invite list`: the invitations stored for one group.
func Invites(load KeyLoader, nickname, groupID string) (invitesView, error) {
	if err := requireGroupID(groupID); err != nil {
		return invitesView{}, err
	}
	session, err := openSessionAs(load, nickname, false)
	if err != nil {
		return invitesView{}, err
	}
	defer session.db.Close()
	entries, err := session.store.listInvites(session.me, groupID)
	return invitesView{entries}, userInputError(err)
}

func acceptGroupCommand(c *cli.Command) (acceptView, error) {
	return Accept(cliKeys(c), c.String("identity"), c.String("invite"))
}

// Accept is `groupchat accept`: the group stays pending until every member
// has accepted.
func Accept(load KeyLoader, nickname, inviteID string) (acceptView, error) {
	session, err := openSessionAs(load, nickname, true)
	if err != nil {
		return acceptView{}, err
	}
	defer session.db.Close()
	var groupID, inviteState, groupState, invitee string
	err = session.store.db.QueryRow(`SELECT i.group_id, i.state, g.state, i.invitee_npub FROM groupchat_invites i JOIN groupchat_groups g ON g.local_npub = i.local_npub AND g.group_id = i.group_id WHERE i.local_npub = ? AND i.invite_id = ?`, session.me, inviteID).Scan(&groupID, &inviteState, &groupState, &invitee)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil {
		return acceptView{}, err
	}
	if invitee == session.me && inviteState == string(InviteActive) && groupState == string(StateActive) {
		if err := finishLocalActivation(session, groupID); err != nil {
			return acceptView{}, err
		}
		return acceptView{GroupID: groupID, State: string(StateActive)}, nil
	}
	env, err := session.store.AcceptInvite(inviteID, session.me)
	if err != nil {
		return acceptView{}, userInputError(err)
	}
	creatorSK, found, err := secretForNpub(session.ks, env.CreatorNpub)
	if err != nil {
		return acceptView{}, err
	}
	if !found {
		// The creator is on another device: send the acceptance through the
		// relay. The group turns active when the creator's activation arrives.
		if _, err := session.store.PrepareControlFanout(session.sk, env, 0, controlFanoutRetries); err != nil {
			return acceptView{}, fmt.Errorf("queue acceptance for %s: %w", env.CreatorNpub, err)
		}
		return session.acceptResult(env.GroupID)
	}
	verified, _, err := verifyDelivery(session.sk, creatorSK, env)
	if err != nil {
		return acceptView{}, err
	}
	activations, err := session.store.ReceiveAcceptance(verified)
	if err != nil {
		return acceptView{}, err
	}
	if len(activations) == 0 {
		activations, err = session.store.localActivations(env.CreatorNpub, env.GroupID)
		if err != nil {
			return acceptView{}, err
		}
	}
	if err := deliverActivations(session, creatorSK, env.CreatorNpub, activations); err != nil {
		return acceptView{}, err
	}
	return session.acceptResult(env.GroupID)
}

func (s cliSession) acceptResult(groupID string) (acceptView, error) {
	group, err := s.store.GetGroup(s.me, groupID)
	if err != nil {
		return acceptView{}, err
	}
	return acceptView{GroupID: group.ID, State: string(group.State)}, nil
}

func finishLocalActivation(session cliSession, groupID string) error {
	group, err := session.store.GetGroup(session.me, groupID)
	if err != nil {
		return err
	}
	creatorSK, found, err := secretForNpub(session.ks, group.Creator)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	activations, err := session.store.localActivations(group.Creator, groupID)
	if err != nil {
		return err
	}
	return deliverActivations(session, creatorSK, group.Creator, activations)
}

func deliverActivations(session cliSession, creatorSK nostr.SecretKey, creator string, activations []Envelope) error {
	recipients := make([]nostr.SecretKey, len(activations))
	local := make([]bool, len(activations))
	remote := []Envelope(nil)
	for i, activation := range activations {
		recipientSK, ok, lookupErr := secretForNpub(session.ks, activation.InviteeNpub)
		if lookupErr != nil {
			return lookupErr
		}
		recipients[i], local[i] = recipientSK, ok
		if !ok {
			remote = append(remote, activation)
		}
	}
	// invitees on other devices get their activation through the relay
	if err := session.store.QueueActivations(creatorSK, remote); err != nil {
		return err
	}
	for i, activation := range activations {
		if !local[i] {
			continue
		}
		verifiedAct, _, deliverErr := verifyDelivery(creatorSK, recipients[i], activation)
		if deliverErr != nil {
			return deliverErr
		}
		if err := session.store.MarkLocalActivationDelivered(creator, activation.GroupID, activation.InviteID); err != nil {
			return err
		}
		if os.Getenv("HYPHAE_HALT_BEFORE_ACTIVATION_RECEIVE") == activation.InviteID {
			os.Exit(75)
		}
		if _, err := session.store.ReceiveActivation(verifiedAct); err != nil {
			return err
		}
	}
	return nil
}
