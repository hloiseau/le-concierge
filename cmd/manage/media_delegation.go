package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path/filepath"

	"github.com/hloiseau/le-concierge/internal/config"
	"github.com/hloiseau/le-concierge/internal/store"
	"github.com/hloiseau/le-concierge/internal/upstream"
)

func checkMediaDelegation(ctx context.Context, c config.Config, client *upstream.Client, out io.Writer) error {
	pair := c.ErisMediaRequestDelegation
	if pair == nil {
		return errors.New("media request delegation is not configured")
	}
	path, err := filepath.Abs(c.DatabasePath)
	if err != nil {
		return err
	}
	source := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", source.String())
	if err != nil {
		return err
	}
	defer db.Close()
	accounts := store.Store{DB: db}
	owner, err := accounts.UserByDiscord(ctx, pair.OwnerDiscordID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return errors.New("could not read Hub account links")
	}
	if err != nil || owner.PlexID == "" {
		return errors.New("media request beneficiary is not linked")
	}
	id, err := client.SeerrUser(ctx, c.SeerrURL, c.SeerrAPIKey, owner.PlexID)
	if err != nil || client.VerifySeerrMember(ctx, c.SeerrURL, c.SeerrAPIKey, id) != nil {
		return errors.New("could not verify the beneficiary's Seerr identity")
	}
	return json.NewEncoder(out).Encode(map[string]bool{
		"beneficiarySeerrIdentityVerified": true,
		"actorAlreadyAdmin":                c.Admin(pair.ActorDiscordID),
	})
}
