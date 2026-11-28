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

func (b *Bot) manageChannel(ctx context.Context, user string, r discordchannels.Request) string {
	c := discordchannels.Client{Catalog: b.interestCatalog(), BotID: b.Config.DiscordClientID, Token: b.Config.DiscordBotToken, HTTP: b.Client}
	result, err := c.Manage(ctx, user, r)
	if err == nil {
		return result
	}
	var fs *os.PathError
	if errors.As(err, &fs) {
		return "L’état du catalogue ne peut pas être confirmé. Vérifiez le stockage persistant des centres d’intérêt."
	}
	return "Gestion du salon : " + err.Error() + "."
}
