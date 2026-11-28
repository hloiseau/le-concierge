package discordchannels

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// Interest is the same choice for the public panel and the private /salons menu.
type Interest struct {
	Key       string `json:"key"`
	Label     string `json:"label"`
	RoleID    string `json:"roleId"`
	ChannelID string `json:"channelId"`
}

type Catalog struct {
	Path, Guild, PanelID string
	Seed                 []Interest
}

type journal struct {
	Guild string     `json:"guild"`
	Added []Interest `json:"added"`
	// A POST might have reached Discord even when its response is lost.
	RolePosts map[string]string         `json:"rolePosts,omitempty"`
	Creating  map[string]pendingChannel `json:"creating"`
}

type pendingChannel struct {
	Receipt  string `json:"receipt,omitempty"`
	ID       string `json:"id,omitempty"`
	Interest string `json:"interest,omitempty"`
}

func (c Catalog) load() (journal, error) {
	j := journal{Guild: c.Guild, Creating: map[string]pendingChannel{}, RolePosts: map[string]string{}}
	if c.Path == "" {
		return j, nil
	}
	b, err := os.ReadFile(c.Path)
	if errors.Is(err, os.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return j, err
	}
	j = journal{}
	if err = json.Unmarshal(b, &j); err != nil || j.Guild != c.Guild || j.Creating == nil {
		return j, errors.New("catalogue Discord illisible ou associé à un autre serveur")
	}
	if j.RolePosts == nil {
		j.RolePosts = map[string]string{}
	}
	return j, nil
}

func (c Catalog) Choices() ([]Interest, error) {
	j, err := c.load()
	if err != nil {
		return nil, err
	}
	return c.published(j)
}

func (c Catalog) published(j journal) ([]Interest, error) {
	out := slices.Clone(c.Seed)
	for _, item := range j.Added {
		if item.ChannelID != "" {
			out = append(out, item)
		}
	}
	keys, roles := map[string]bool{}, map[string]bool{}
	for _, item := range out {
		if !ID(item.RoleID) || !ID(item.ChannelID) || keys[item.Key] || roles[item.RoleID] || item.RoleID == c.Guild {
			return nil, errors.New("conflit dans le catalogue des centres d’intérêt")
		}
		keys[item.Key], roles[item.RoleID] = true, true
	}
	if len(out) > 25 {
		return nil, errors.New("le sélecteur Discord accepte 25 choix")
	}
	return out, nil
}

// Serialize administrative requests, including across bot processes sharing the volume.
// Readers see the last published snapshot during Discord I/O.
func (c Catalog) lock() (func(), error) {
	if c.Path == "" {
		return nil, errors.New("le stockage persistant des centres d’intérêt doit être configuré")
	}
	file, err := os.OpenFile(c.Path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, errors.New("une autre modification du catalogue est en cours")
	}
	return func() { file.Close() }, nil
}

func (c Catalog) save(j journal) error {
	dir := filepath.Dir(c.Path)
	f, err := os.CreateTemp(dir, ".interets-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(j); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), c.Path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (c Catalog) lookup(j journal, label string) (Interest, error) {
	var found Interest
	for _, list := range [][]Interest{c.Seed, j.Added} {
		for _, item := range list {
			if strings.EqualFold(item.Label, label) || item.Key == label {
				if found.Key != "" {
					return Interest{}, fmt.Errorf("plusieurs centres correspondent à %q", label)
				}
				found = item
			}
		}
	}
	return found, nil
}
