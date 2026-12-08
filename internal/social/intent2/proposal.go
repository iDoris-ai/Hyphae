package intent2

// Stub until the proposals slice: every propose is rejected.
func (s *Session) applyPropose(int, string, *Propose) bool { return false }
func (s *Session) voidLapsedProposal(int64)                {}
func (s *Session) CurrentProposal() (string, map[string]any, int, bool) {
	return "", nil, -1, false
}
