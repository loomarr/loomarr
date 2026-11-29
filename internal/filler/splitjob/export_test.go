package splitjob

import "github.com/loomarr/loomarr/internal/filler/split"

func structureDecisionSHA256ForInterval(proposal SplitProposal, segment split.Segment) string {
	authority, ok := structureDecisionAuthorityForInterval(proposal, segment)
	if !ok {
		return ""
	}
	return authority.sha256
}
