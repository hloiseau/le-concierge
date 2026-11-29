package discord

import (
	"context"
	"errors"
	"os"

	"github.com/hloiseau/le-concierge/internal/discordchannels"
)

func (b *Bot) interestCatalog() discordchannels.Catalog {
	return discordchannels.Catalog{Guild: b.Config.DiscordGuildID, PanelID: b.Config.DiscordInterestsChannelID, Path: b.Config.DiscordInterestsStateFile, Seed: b.Config.DiscordInterests}
}

func (b *Bot) guildAdminClient() discordchannels.Client {
	return discordchannels.Client{Catalog: b.interestCatalog(), BotID: b.Config.DiscordClientID, Token: b.Config.DiscordBotToken, HTTP: b.Client}
}

func (b *Bot) manageChannel(ctx context.Context, user string, r discordchannels.Request) string {
	result, err := b.guildAdminClient().Manage(ctx, user, r)
	if err == nil {
		return result
	}
	var fs *os.PathError
	if errors.As(err, &fs) {
		return "L’état du catalogue ne peut pas être confirmé. Vérifiez le stockage persistant des centres d’intérêt."
	}
	return "Gestion du salon : " + err.Error() + "."
}

func (b *Bot) timeoutMember(ctx context.Context, user string, r discordchannels.TimeoutRequest) string {
	// Two concurrent instructions must not replace a timeout that the first one just set.
	if r.Target != "" {
		if _, busy := b.activeTimeouts.LoadOrStore(r.Target, struct{}{}); busy {
			return "Une demande de mise en sourdine est déjà en cours pour ce membre."
		}
		defer b.activeTimeouts.Delete(r.Target)
	}
	result, err := b.guildAdminClient().Timeout(ctx, user, r)
	if err != nil {
		return err.Error() + "."
	}
	return result
}
