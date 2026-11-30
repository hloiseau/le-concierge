package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/url"
	"path/filepath"
	"time"

	"github.com/hloiseau/le-concierge/internal/config"
	"github.com/hloiseau/le-concierge/internal/store"
	"github.com/hloiseau/le-concierge/internal/upstream"
)

type delegatedFilm struct {
	tmdbID      int64
	from, until time.Time
}

func runDelegatedFilmCheck(args []string, out io.Writer) error {
	f := flag.NewFlagSet("check-delegated-film", flag.ContinueOnError)
	database := f.String("database", "", "Hub database path (opened read-only)")
	tmdbID := f.Int64("tmdb-id", 0, "TMDB ID of the requested film")
	start := f.String("from", "", "start of the observed exchange (RFC3339, inclusive)")
	end := f.String("until", "", "end of the observed exchange (RFC3339, exclusive)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *tmdbID <= 0 {
		return errors.New("positive --tmdb-id required")
	}
	from, err := time.Parse(time.RFC3339Nano, *start)
	if err != nil {
		return errors.New("valid --from timestamp required")
	}
	until, err := time.Parse(time.RFC3339Nano, *end)
	if err != nil || !until.After(from) {
		return errors.New("--until must be later than --from")
	}
	c, err := config.Load()
	if err != nil {
		return err
	}
	if *database != "" {
		c.DatabasePath = *database
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return checkMediaDelegation(ctx, c, upstream.New(), &delegatedFilm{tmdbID: *tmdbID, from: from, until: until}, out)
}

func checkMediaDelegation(ctx context.Context, c config.Config, client *upstream.Client, film *delegatedFilm, out io.Writer) error {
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
	if film != nil {
		key := store.SeerrAttemptKey(c.SeerrURL, owner.ID, id, "movie", film.tmdbID, nil)
		receipt, err := accounts.SeerrReceipt(ctx, key)
		if errors.Is(err, sql.ErrNoRows) || err == nil && receipt == 0 {
			return errors.New("no confirmed receipt for this beneficiary and film")
		}
		if err != nil {
			return errors.New("could not read the stored receipt")
		}
		match, err := client.CompareFilmReceipt(ctx, c.SeerrURL, c.SeerrAPIKey, receipt, id, film.tmdbID, film.from, film.until)
		if err != nil {
			return errors.New("Seerr did not confirm this film receipt in the supplied time window")
		}
		current, err := accounts.UserByDiscord(ctx, pair.OwnerDiscordID)
		if err != nil || current.ID != owner.ID || current.PlexID != owner.PlexID {
			return errors.New("beneficiary account link changed during the check")
		}
		linked, err := client.SeerrUser(ctx, c.SeerrURL, c.SeerrAPIKey, current.PlexID)
		if err != nil || linked != id {
			return errors.New("beneficiary Seerr identity changed during the check")
		}
		return json.NewEncoder(out).Encode(struct {
			RequestID int64 `json:"requestId"`
			Matches   bool  `json:"matchesBeneficiary"`
		}{receipt, match})
	}
	return json.NewEncoder(out).Encode(map[string]bool{
		"beneficiarySeerrIdentityVerified": true,
		"actorAlreadyAdmin":                c.Admin(pair.ActorDiscordID),
	})
}
