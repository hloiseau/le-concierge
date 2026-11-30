package discord

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/hloiseau/le-concierge/internal/config"
	"github.com/hloiseau/le-concierge/internal/eris"
)

func explicitErisMention(m *discordgo.Message, botID string) bool {
	if !strings.Contains(m.Content, "<@"+botID+">") && !strings.Contains(m.Content, "<@!"+botID+">") {
		return false
	}
	return slices.ContainsFunc(m.Mentions, func(u *discordgo.User) bool { return u != nil && u.ID == botID })
}

func localReply(m *discordgo.Message) bool {
	return m != nil && localReplyInGuild(m, m.GuildID)
}

func localReplyInGuild(m *discordgo.Message, guildID string) bool {
	if m.Type != discordgo.MessageTypeReply || m.MessageReference == nil {
		return false
	}
	ref := m.MessageReference
	return ref.Type == discordgo.MessageReferenceTypeDefault && config.Snowflake(ref.MessageID) && ref.MessageID != m.ID &&
		ref.ChannelID == m.ChannelID && (ref.GuildID == "" || ref.GuildID == guildID)
}

func visibleReplyMessage(message, current *discordgo.Message, botID string) bool {
	return message != nil && config.Snowflake(message.ID) && message.ChannelID == current.ChannelID &&
		(message.GuildID == "" || message.GuildID == current.GuildID) && message.WebhookID == "" &&
		message.Flags&discordgo.MessageFlagsEphemeral == 0 && message.Author != nil &&
		config.Snowflake(message.Author.ID) && message.Author.Bot == (message.Author.ID == botID) &&
		(message.Type == discordgo.MessageTypeDefault || message.Type == discordgo.MessageTypeReply)
}

// VerifiedErisReplyTarget is shared by the Gateway and the API's independent
// Discord read. A reply to another member only invites Eris with an inline mention.
func VerifiedErisReplyTarget(m *discordgo.Message, botID string) *discordgo.Message {
	if !localReply(m) {
		return nil
	}
	r := m.ReferencedMessage
	if !visibleReplyMessage(r, m, botID) || r.ID != m.MessageReference.MessageID ||
		(!r.Author.Bot && !explicitErisMention(m, botID)) {
		return nil
	}
	return r
}

func mayReadReplyHistory(ctx context.Context, s *discordgo.Session, m *discordgo.Message) bool {
	opt := discordgo.WithContext(ctx)
	ch, err := s.Channel(m.ChannelID, opt)
	if err != nil || ch == nil || ch.ID != m.ChannelID || ch.GuildID != m.GuildID {
		return false
	}
	scope := ch.ID
	if ch.IsThread() {
		scope = ch.ParentID // Threads inherit permission overwrites from their parent.
		if !config.Snowflake(scope) {
			return false
		}
	}
	perms, err := s.UserChannelPermissions(m.Author.ID, scope, opt)
	const need = discordgo.PermissionViewChannel | discordgo.PermissionReadMessageHistory
	if err != nil || perms&need != need {
		return false
	}
	if ch.Type == discordgo.ChannelTypeGuildPrivateThread && perms&discordgo.PermissionManageThreads == 0 {
		member, err := s.ThreadMember(ch.ID, m.Author.ID, false, opt)
		return err == nil && member != nil && member.ID == ch.ID && member.UserID == m.Author.ID
	}
	return true
}

func discordExcerpt(m *discordgo.Message, guildID string, quoted bool) eris.DiscordExcerpt {
	nick := ""
	if m.Member != nil {
		nick = m.Member.Nick
	}
	excerpt := eris.DiscordExcerpt{MessageID: m.ID, Author: discordSpeaker(m.Author.ID, nick, m.Author.GlobalName, m.Author.Username),
		Text: m.Content, Quoted: quoted, ByEris: m.Author.Bot}
	if localReplyInGuild(m, guildID) {
		excerpt.ReplyTo = m.MessageReference.MessageID
	}
	return excerpt
}

func (b *Bot) replyContext(ctx context.Context, s *discordgo.Session, current *discordgo.Message) (*discordgo.Message, []eris.DiscordExcerpt) {
	botID := b.Config.DiscordClientID
	explicit := explicitErisMention(current, botID)
	canRead := func() bool {
		return explicit && b.Config.DiscordMessageContent && s != nil && mayReadReplyHistory(ctx, s, current)
	}
	if !localReply(current) {
		if current.Type == discordgo.MessageTypeDefault && current.MessageReference == nil && !current.Timestamp.IsZero() && canRead() {
			return nil, b.precedingContext(ctx, s, current, current)
		}
		return nil, nil
	}
	quote := VerifiedErisReplyTarget(current, botID)
	if current.ReferencedMessage != nil && quote == nil {
		return nil, nil
	}
	readHistory := canRead()
	if quote == nil && readHistory {
		fresh, err := s.ChannelMessage(current.ChannelID, current.MessageReference.MessageID, discordgo.WithContext(ctx))
		if err == nil {
			resolved := *current
			resolved.ReferencedMessage = fresh
			quote = VerifiedErisReplyTarget(&resolved, botID)
		}
	}
	if quote == nil {
		return nil, nil
	}
	var out []eris.DiscordExcerpt
	if readHistory {
		out = b.precedingContext(ctx, s, current, quote)
	}
	// An ordinary Eris reply already has its own cited text and provenance.
	if !quote.Author.Bot || erisReference(current, b.Config.DiscordClientID) == "" {
		out = append(out, discordExcerpt(quote, current.GuildID, true))
	}
	return quote, out
}

// The last few messages can include a member's reply to an older conversation.
// Follow only that member's recent reply and its parent, in the same channel.
func (b *Bot) precedingContext(ctx context.Context, s *discordgo.Session, current, anchor *discordgo.Message) []eris.DiscordExcerpt {
	recent, err := s.ChannelMessages(current.ChannelID, ErisContextLimit, anchor.ID, "", "", discordgo.WithContext(ctx))
	if err != nil || len(recent) > ErisContextLimit || anchor.Timestamp.IsZero() {
		return nil
	}
	botID := b.Config.DiscordClientID
	known := make(map[string]*discordgo.Message, len(recent))
	selected := make(map[string]*discordgo.Message, len(recent))
	before, _ := strconv.ParseUint(anchor.ID, 10, 64)
	var bridge *discordgo.Message
	for _, msg := range recent { // Newest first, strictly before the anchor.
		if !visibleReplyMessage(msg, current, botID) || msg.Timestamp.IsZero() || msg.Timestamp.After(anchor.Timestamp) {
			continue
		}
		id, err := strconv.ParseUint(msg.ID, 10, 64)
		if err != nil || id >= before {
			continue
		}
		before, known[msg.ID] = id, msg
		age := anchor.Timestamp.Sub(msg.Timestamp)
		if age <= 30*time.Minute && strings.TrimSpace(msg.Content) != "" {
			selected[msg.ID] = msg
			if anchor == current && bridge == nil && age <= erisFollowupWindow && msg.Author.ID == current.Author.ID && localReplyInGuild(msg, current.GuildID) {
				bridge = msg
			}
		}
	}
	for depth := 0; bridge != nil && depth < 2 && localReplyInGuild(bridge, current.GuildID); depth++ {
		targetID := bridge.MessageReference.MessageID
		if !olderSnowflake(targetID, bridge.ID) {
			break
		}
		target := known[targetID]
		if target == nil {
			target, err = s.ChannelMessage(current.ChannelID, targetID, discordgo.WithContext(ctx))
			if err != nil {
				break
			}
		}
		if !visibleReplyMessage(target, current, botID) || target.ID != targetID || target.Timestamp.IsZero() ||
			target.Timestamp.After(bridge.Timestamp) || strings.TrimSpace(target.Content) == "" {
			break
		}
		selected[target.ID] = target
		bridge = target
	}
	out := make([]eris.DiscordExcerpt, 0, len(selected))
	for _, msg := range selected {
		out = append(out, discordExcerpt(msg, current.GuildID, false))
	}
	slices.SortFunc(out, func(a, b eris.DiscordExcerpt) int {
		if len(a.MessageID) != len(b.MessageID) {
			return len(a.MessageID) - len(b.MessageID)
		}
		return strings.Compare(a.MessageID, b.MessageID)
	})
	return out
}

func olderSnowflake(a, b string) bool {
	first, errA := strconv.ParseUint(a, 10, 64)
	second, errB := strconv.ParseUint(b, 10, 64)
	return errA == nil && errB == nil && first < second
}
