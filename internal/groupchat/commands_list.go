package groupchat

import (
	"context"
	"fmt"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/urfave/cli/v3"
)

type groupListEntry struct {
	GroupID   string   `json:"group_id"`
	Name      string   `json:"name"`
	State     string   `json:"state"`
	Creator   string   `json:"creator_npub"`
	Members   []string `json:"members"`
	UpdatedAt int64    `json:"updated_at"`
}

type memberEntry struct {
	Npub      string `json:"npub"`
	State     string `json:"state"`
	IsCreator bool   `json:"is_creator"`
}

type groupsView struct {
	Groups []groupListEntry `json:"groups"`
}

type membersView struct {
	Members []memberEntry `json:"members"`
}

var listCmd = &cli.Command{
	Name:  "list",
	Usage: "List the groups this identity belongs to",
	Flags: localIdentityFlags(),
	Action: func(ctx context.Context, c *cli.Command) error {
		view, err := List(cliKeys(c), c.String("identity"))
		if err != nil {
			return err
		}
		common.Emit(common.JSONMode(c), view, func() {
			for _, e := range view.Groups {
				fmt.Printf("%s %s %s\n", e.GroupID, e.State, e.Name)
			}
		})
		return nil
	},
}

// List is `groupchat list`: the groups nickname belongs to.
func List(load KeyLoader, nickname string) (groupsView, error) {
	session, err := openSessionAs(load, nickname, false)
	if err != nil {
		return groupsView{}, err
	}
	defer session.db.Close()
	groups, err := session.store.ListGroups(session.me)
	if err != nil {
		return groupsView{}, err
	}
	entries := make([]groupListEntry, 0, len(groups))
	for _, g := range groups {
		entries = append(entries, groupListEntry{GroupID: g.ID, Name: g.Name, State: string(g.State),
			Creator: g.Creator, Members: append([]string{}, g.Roster...), UpdatedAt: g.UpdatedAt})
	}
	return groupsView{entries}, nil
}

var membersCmd = &cli.Command{
	Name:  "members",
	Usage: "List one group's members and their state",
	Flags: append([]cli.Flag{
		&cli.StringFlag{Name: "group-id", Required: true, Usage: "Group id"},
	}, localIdentityFlags()...),
	Action: func(ctx context.Context, c *cli.Command) error {
		view, err := Members(cliKeys(c), c.String("identity"), c.String("group-id"))
		if err != nil {
			return err
		}
		common.Emit(common.JSONMode(c), view, func() {
			for _, m := range view.Members {
				fmt.Println(m.Npub, m.State)
			}
		})
		return nil
	},
}

// Members is `groupchat members`: one group's members, creator first.
func Members(load KeyLoader, nickname, groupID string) (membersView, error) {
	if err := requireGroupID(groupID); err != nil {
		return membersView{}, err
	}
	session, err := openSessionAs(load, nickname, false)
	if err != nil {
		return membersView{}, err
	}
	defer session.db.Close()
	members, err := session.store.listMembers(session.me, groupID)
	if err != nil {
		return membersView{}, userInputError(err)
	}
	return membersView{members}, nil
}

// MemberEntry is one row of a group's member list.
type MemberEntry = memberEntry

// ListMembers returns one group's members, creator first. It is the read the
// `groupchat members` command uses, exported for the TUI.
func (s *Store) ListMembers(localNpub, groupID string) ([]MemberEntry, error) {
	return s.listMembers(localNpub, groupID)
}

func (s *Store) listMembers(localNpub, groupID string) ([]memberEntry, error) {
	if _, err := s.GetGroup(localNpub, groupID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT npub, state, is_creator FROM groupchat_members WHERE local_npub = ? AND group_id = ? ORDER BY is_creator DESC, npub`, localNpub, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	members := []memberEntry{}
	for rows.Next() {
		var m memberEntry
		var creator int
		if err := rows.Scan(&m.Npub, &m.State, &creator); err != nil {
			return nil, err
		}
		m.IsCreator = creator == 1
		members = append(members, m)
	}
	return members, rows.Err()
}
