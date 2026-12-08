package intent2

import "maps"

// voidLapsedProposal applies rule 10 lazily: before Matched, a current
// proposal past its valid_until is voided together with its accepts, and the
// session stays where it is with no current proposal.
func (s *Session) voidLapsedProposal(now int64) {
	if s.state.Terminal() || s.state == Matched {
		return
	}
	if s.propID != "" && s.propUntil > 0 && now > s.propUntil {
		s.propID, s.propTerms, s.propBy, s.propUntil = "", nil, -1, 0
		s.propBase, s.propBaseTerms = "", nil
		s.accepted = [2]bool{}
	}
}

// CurrentProposal returns the current proposal: event ID, full terms (a
// counter already resolved), its author side, and whether there is one.
func (s *Session) CurrentProposal() (id string, terms map[string]any, by int, ok bool) {
	return s.propID, cloneFields(s.propTerms), s.propBy, s.propID != ""
}

// applyPropose applies a proposal (01 §3.3 rule 1). With no current proposal
// it must carry full terms and no base; with one, a counter must reference
// the current proposal as base and is resolved here. Two proposals with the
// same predecessor were sent without seeing each other (crossing): the
// intent author A's proposal wins — it replaces B's current proposal (B's
// proposal count is refunded, accepts cleared); any other crossing proposal
// is void and rejected without counting. Any other base mismatch is rejected
// as "not yet" and may be replayed later. No side proposes twice in a row,
// each side is capped at MaxProposals, and a new proposal voids all earlier
// accepts.
func (s *Session) applyPropose(side int, id string, b *Propose) bool {
	if s.state != Responded && s.state != Disclosing && s.state != Proposing {
		return false
	}
	inBase := b.Base // "" for a full-terms proposal: its predecessor is the empty chain start
	var terms map[string]any
	crossing := false
	switch {
	case s.propID == "" && b.Terms != nil:
		terms = b.Terms
	case s.propID != "" && b.Terms == nil && b.Base == s.propID:
		terms = resolveTerms(s.propTerms, b)
	case s.propID != "" && inBase == s.propBase:
		// Same predecessor as the current proposal: the two were sent
		// without seeing each other. Only A's proposal beats B's.
		if side != 0 || s.propBy != 1 {
			s.void[id] = true // remembered, so a replay cannot apply it later
			return false
		}
		crossing = true
		if b.Terms != nil {
			terms = b.Terms
		} else {
			if s.propBaseTerms == nil {
				return false
			}
			terms = resolveTerms(s.propBaseTerms, b)
		}
	default:
		return false
	}
	if len(terms) < 1 || len(terms) > MaxTerms || s.propBy == side || s.propCount[side] >= MaxProposals {
		return false
	}
	if crossing {
		s.propCount[s.propBy]-- // the replaced proposal does not count toward its side
	} else {
		s.propBase, s.propBaseTerms = s.propID, s.propTerms
	}
	s.propID, s.propTerms, s.propBy = id, cloneFields(terms), side
	if b.ValidUntil != nil {
		s.propUntil = *b.ValidUntil
	} else {
		s.propUntil = 0
	}
	s.propCount[side]++
	s.accepted = [2]bool{}
	s.state = Proposing
	return true
}

// resolveTerms applies a counter's set/unset to the base proposal's terms.
func resolveTerms(base map[string]any, b *Propose) map[string]any {
	terms := maps.Clone(base)
	for k, v := range b.Set {
		terms[k] = v
	}
	for _, k := range b.Unset {
		delete(terms, k)
	}
	return terms
}
