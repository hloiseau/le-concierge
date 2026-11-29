package httpapi

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/hloiseau/le-concierge/internal/eris"
	"github.com/hloiseau/le-concierge/internal/store"
	"github.com/hloiseau/le-concierge/internal/upstream"
)

func mentionsRequestOwner(text, id string) bool {
	return id != "" && (strings.Contains(text, "<@"+id+">") || strings.Contains(text, "<@!"+id+">"))
}

func (s *Server) erisRequestOwner(ctx context.Context, actor store.User, target string) (store.User, string) {
	if target == "" || target == "self" || target == actor.DiscordID {
		return actor, ""
	}
	if !s.Config.Admin(actor.DiscordID) {
		return store.User{}, "admin_required_for_other_member"
	}
	owner, err := s.Store.UserByDiscord(ctx, target)
	if err != nil || owner.PlexID == "" {
		return store.User{}, "target_member_not_linked_not_sent"
	}
	return owner, ""
}

// Recheck the caller's normal Hub grant and their authority to act for the owner.
func (s *Server) revalidateErisRequestOwner(ctx context.Context, actor, owner store.User) error {
	current, err := s.Store.UserByDiscord(ctx, actor.DiscordID)
	if err != nil || current.ID != actor.ID || current.PlexID != actor.PlexID {
		return upstream.ErrDenied
	}
	if _, err = s.grant(ctx, current); err != nil {
		return err
	}
	if owner.ID != actor.ID && !s.Config.Admin(current.DiscordID) {
		return upstream.ErrDenied
	}
	return s.checkErisAccountLink(ctx, owner)
}

func (s *Server) checkErisAccountLink(ctx context.Context, owner store.User) error {
	target, err := s.Store.UserByDiscord(ctx, owner.DiscordID)
	if err != nil || target.ID != owner.ID || target.PlexID != owner.PlexID || target.PlexID == "" {
		return upstream.ErrDenied
	}
	return nil
}

// A configured delegation authorizes this single creation from a verified
// Discord caller. The beneficiary must still be able to request media.
func (s *Server) erisDelegatedCreation(ctx context.Context, caller erisCallerContext, p eris.Plan) eris.ToolReply {
	if s.rate("eris-delegated-request:"+caller.UserID, 20) {
		return erisFailure("rate_limited")
	}
	owner, err := s.Store.UserByDiscord(ctx, p.TargetDiscordID)
	if err != nil || owner.PlexID == "" {
		return erisFailure("target_member_not_linked_not_sent")
	}
	check := func() error {
		if !s.Config.ErisMediaRequestDelegation.Allows(caller.UserID, owner.DiscordID) {
			return upstream.ErrDenied
		}
		if err := s.checkErisAccountLink(ctx, owner); err != nil {
			return err
		}
		_, err := s.grant(ctx, owner)
		return err
	}
	if err := check(); err != nil {
		return erisFailure("beneficiary_access_required_not_sent")
	}
	result := s.erisAgentMedia(ctx, owner, p, check)
	if err := check(); err != nil {
		return erisFailure("request_scope_changed")
	}
	return erisOwnedRequestResult(result, caller.UserID, caller.Username, owner)
}

func erisOwnedRequestResult(reply eris.ToolReply, actorID, actorName string, owner store.User) eris.ToolReply {
	var facts map[string]any
	if json.Unmarshal([]byte(reply.Content), &facts) != nil || facts == nil {
		return erisFailure("request_result_unverified")
	}
	facts["requestOwner"] = map[string]string{"discordId": owner.DiscordID, "name": owner.Name}
	facts["actedBy"] = map[string]string{"discordId": actorID, "name": actorName}
	facts["delegated"] = owner.DiscordID != actorID
	facts["requestOwnerVerified"] = facts["error"] == nil && (facts["status"] == "created" || facts["status"] == "already_created" || facts["requests"] != nil)
	return erisData(facts)
}
