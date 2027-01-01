package intent2

import "maps"

// lapsedAt reports whether the current proposal's valid_until is before the
// signed time at (rule 10). It uses the signed time, not the local clock, so
// both replicas decide alike; a lapsed proposal stays in the chain.
func (s *Session) lapsedAt(at int64) bool { return s.propUntil > 0 && at > s.propUntil }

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
// as "not yet" and may be replayed later, except full terms once the chain
// moved past its opening proposal, which is void. No side proposes twice in a row
// (not even after its own proposal lapsed: a crossing could still void it), a side whose accept stands may not
// propose at all (rule 4: the other side's accept may already be on its way),
// each side is capped at MaxProposals, terms must be term-usable dictionary
// keys with valid values, and a new proposal voids all earlier accepts. A
// proposal on the current chain tail that breaks one of these rules is void,
// except A countering its own current proposal, which is "not yet": B's
// counter of the same base would make it a crossing that A wins. (The rule-4
// verdict depends on arrival order; see ErrVoid.)
func (s *Session) applyPropose(side int, id string, b *Propose) bool {
	if s.state != Responded && s.state != Disclosing && s.state != Proposing {
		if s.state == Matched { // Matched never goes back to negotiating
			s.void[id] = true
		}
		return false
	}
	if s.accepted[side] { // rule 4; with another base, a newer proposal may void that accept first
		// Full terms past the opening can never apply, accept or not.
		if b.Base == s.propID || (s.propID != "" && b.Terms != nil) {
			s.void[id] = true
		}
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
	case s.propID != "" && b.Terms != nil:
		// Full terms once the chain moved past its opening: propBase never
		// goes back to "", so this can never apply (same verdict as a losing
		// crossing opening).
		s.void[id] = true
		return false
	default:
		return false
	}
	// These checks give the same result if the message instead arrives as a
	// crossing proposal (same base terms, same count), so void is final.
	if len(terms) < 1 || len(terms) > MaxTerms || s.propCount[side] >= MaxProposals || !s.termsOK(terms) {
		s.void[id] = true
		return false
	}
	if s.propBy == side {
		// Twice in a row. A countering its own current proposal is only "not
		// yet": B's counter of the same base may still arrive, and then this
		// one is a crossing proposal that A wins. B's never can: against A's
		// counter of the same base it loses the crossing.
		if side == 1 {
			s.void[id] = true
		}
		return false
	}
	// Accepts of the superseded proposal (or the card) become void, exactly as
	// if they had arrived after this proposal: no message slot used (rule 1).
	for k := range 2 {
		if s.accepted[k] {
			s.unapply(k, s.acceptID[k])
		}
	}
	if crossing {
		// So does the replaced proposal: no proposal or message slot used.
		s.propCount[s.propBy]--
		s.unapply(s.propBy, s.propID)
	} else {
		s.propBase, s.propBaseTerms = s.propID, s.propTerms
	}
	s.propID, s.propTerms, s.propBy = id, cloneFields(terms), side
	s.props[id] = true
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

// unapply turns an applied message of side into a void one.
func (s *Session) unapply(side int, id string) {
	delete(s.applied, id)
	s.void[id] = true
	s.counts[side]--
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
