package groupchat

import (
	"context"
	"fmt"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/urfave/cli/v3"
)

// Cmd is the encrypted group fanout command. send persists the fanout and the
// outbox entries. It does not dial a relay.
var Cmd = &cli.Command{
	Name:  "groupchat",
	Usage: "Persist encrypted group fanout",
	Commands: []*cli.Command{
		createCmd,
		listCmd,
		membersCmd,
		inviteCmd,
		acceptCmd,
		sendCmd,
		retryCmd,
		statusCmd,
		historyCmd,
	},
}

var sendCmd = &cli.Command{
	Name:  "send",
	Usage: "Prepare and enqueue one group message",
	Flags: []cli.Flag{
		&cli.StringFlag{Name: "group-id", Required: true, Usage: "Active group id"},
		&cli.StringFlag{Name: "body", Required: true, Usage: "Message body"},
		&cli.StringFlag{Name: "logical-id", Usage: "Stable send key; generated when empty"},
		&cli.IntFlag{Name: "max-retries", Value: DefaultSendMaxRetries, Usage: "Retry budget stored with the fanout"},
		&cli.StringFlag{Name: "identity", Usage: "Sender nickname; default identity when empty"},
		&cli.BoolFlag{Name: "password-stdin", Usage: "Read an encrypted keystore password from stdin"},
	},
	Action: func(ctx context.Context, c *cli.Command) error {
		report, err := sendMessage(c)
		if err != nil {
			return err
		}
		common.Emit(common.JSONMode(c), report, func() {
			fmt.Printf("queued %d logical %s\n", len(report.Recipients), report.LogicalID)
			for _, recipient := range report.Recipients {
				fmt.Printf("%s %s %s\n", recipient.RecipientNpub, recipient.QueueID, recipient.EventID)
			}
		})
		return nil
	},
}

func sendMessage(c *cli.Command) (FanoutReport, error) {
	return Send(cliKeys(c), c.String("identity"), c.String("group-id"), c.String("body"), c.String("logical-id"), c.Int("max-retries"))
}

// Send is `groupchat send`: it queues body for every other member of an
// active group under logicalID, a new one when empty.
func Send(load KeyLoader, nickname, groupID, body, logicalID string, maxRetries int) (FanoutReport, error) {
	if err := requireGroupID(groupID); err != nil {
		return FanoutReport{}, err
	}
	if logicalID != "" {
		if err := requireLogicalID(logicalID); err != nil {
			return FanoutReport{}, err
		}
	}
	if logicalID == "" {
		id, err := NewOpaqueID()
		if err != nil {
			return FanoutReport{}, err
		}
		logicalID = id
	}
	session, err := openSessionAs(load, nickname, true)
	if err != nil {
		return FanoutReport{}, err
	}
	defer session.db.Close()
	report, err := enqueueThroughProvider(session.store, session.sk, groupID, logicalID, body, maxRetries)
	if err != nil {
		err = fmt.Errorf("logical %s: %w", logicalID, err)
		if len(report.Recipients) > 0 {
			// partial fanout: the caller gets who was queued and who failed
			return FanoutReport{}, common.NewExitErrorWithData(common.ErrCodeOther, err, report)
		}
		return FanoutReport{}, userInputError(err)
	}
	return report, nil
}

func localIdentityFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "identity", Usage: "Local nickname; default identity when empty"},
		&cli.BoolFlag{Name: "password-stdin", Usage: "Read an encrypted keystore password from stdin"},
	}
}

func emitGroupID(c *cli.Command, view groupIDView) error {
	common.Emit(common.JSONMode(c), view, func() { fmt.Println(view.GroupID) })
	return nil
}

var createCmd = &cli.Command{
	Name:  "create",
	Usage: "Create a group and hand local invitations to co-located invitees",
	Flags: append([]cli.Flag{
		&cli.StringFlag{Name: "name", Required: true, Usage: "Group name"},
		&cli.StringSliceFlag{Name: "invitee", Required: true, Usage: "Invitee npub"},
	}, localIdentityFlags()...),
	Action: func(ctx context.Context, c *cli.Command) error {
		view, err := createGroupCommand(c)
		if err != nil {
			return err
		}
		return emitGroupID(c, view)
	},
}

var inviteCmd = &cli.Command{
	Name:  "invite",
	Usage: "Show group invitations",
	Commands: []*cli.Command{
		{
			Name:  "list",
			Usage: "List invitations stored for one group",
			Flags: append([]cli.Flag{
				&cli.StringFlag{Name: "group", Required: true, Usage: "Group id"},
			}, localIdentityFlags()...),
			Action: func(ctx context.Context, c *cli.Command) error {
				entries, err := listInvitesCommand(c)
				if err != nil {
					return err
				}
				common.Emit(common.JSONMode(c), map[string]any{"invites": entries}, func() {
					for _, invite := range entries {
						fmt.Println(invite.InviteeNpub)
					}
				})
				return nil
			},
		},
	},
}

var acceptCmd = &cli.Command{
	Name:  "accept",
	Usage: "Accept an invitation; state is pending until every member has accepted",
	Flags: append([]cli.Flag{
		&cli.StringFlag{Name: "invite", Required: true, Usage: "Invitation id"},
	}, localIdentityFlags()...),
	Action: func(ctx context.Context, c *cli.Command) error {
		view, err := acceptGroupCommand(c)
		if err != nil {
			return err
		}
		common.Emit(common.JSONMode(c), view, func() {
			if view.State == string(StateActive) {
				fmt.Println(view.GroupID)
				return
			}
			fmt.Println(view.GroupID, view.State)
		})
		return nil
	},
}
