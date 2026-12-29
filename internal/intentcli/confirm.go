package intentcli

// confirmBody leaves the proposal key out when the match had no proposal.
func confirmBody(intentID, proposalID string) map[string]any {
	body := map[string]any{"v": 2, "type": "confirm", "intent": intentID}
	if proposalID != "" {
		body["proposal"] = proposalID
	}
	return body
}
