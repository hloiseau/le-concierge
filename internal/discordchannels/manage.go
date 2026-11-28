package discordchannels

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Request struct{ Operation, Channel, Name, Interest string }

func validLabel(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= 80 && !strings.ContainsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) && !strings.ContainsRune(" -–—'’.,:;!?()/&+", r)
	})
}
func channelName(s string) string {
	name := strings.ToLower(strings.Join(strings.Fields(s), "-"))
	if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsFunc(s, unicode.IsControl) || strings.ContainsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) && r != '-' && r != '_'
	}) {
		return ""
	}
	return name
}

func (r Request) valid() bool {
	if r.Interest != "" && !validLabel(r.Interest) {
		return false
	}
	switch r.Operation {
	case "creer":
		return r.Channel == "" && channelName(r.Name) != ""
	case "renommer":
		return ID(r.Channel) && channelName(r.Name) != "" && r.Interest == ""
	case "rattacher":
		return ID(r.Channel) && r.Name == "" && r.Interest != ""
	}
	return false
}

func (c Client) Manage(ctx context.Context, user string, r Request) (string, error) {
	if !r.valid() || r.Operation == "rattacher" && r.Channel == c.Catalog.PanelID {
		return "", errors.New("précisez le salon texte, son nom ou le centre d’intérêt demandé")
	}
	unlock, err := c.Catalog.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	j, err := c.Catalog.load()
	if err != nil {
		return "", err
	}
	if _, err = c.Catalog.published(j); err != nil {
		return "", err
	}
	if err = c.verifyBot(ctx); err != nil {
		return "", err
	}
	a, err := c.authority(ctx, user)
	if err != nil {
		return "", err
	}
	var ch *channel
	if r.Channel != "" {
		target, err := c.readChannel(ctx, r.Channel)
		if err != nil {
			return "", err
		}
		ch = &target
	}
	if r.Operation == "renommer" {
		if err = a.require(ch, manageChannels); err != nil {
			return "", err
		}
		name := channelName(r.Name)
		if ch.Name != name {
			if err = c.request(ctx, "PATCH", "/channels/"+ch.ID, map[string]string{"name": name}, nil); err != nil {
				return "", err
			}
		}
		verified, err := c.readChannel(ctx, ch.ID)
		if err != nil || verified.Name != name {
			return "", unknown
		}
		return "Nom du salon vérifié sur Discord, #" + verified.Name + ".", nil
	}

	name := channelName(r.Name)
	if r.Operation == "creer" {
		if err = a.require(nil, manageChannels); err != nil {
			return "", err
		}
		if r.Interest != "" {
			if err = a.require(nil, manageRoles|view); err != nil {
				return "", err
			}
		}
		if pending, ok := j.Creating[name]; ok {
			if !strings.EqualFold(pending.Interest, r.Interest) {
				return "", unknown
			}
		} else {
			var rooms []channel
			if err = c.request(ctx, "GET", "/guilds/"+a.guild+"/channels", nil, &rooms); err != nil {
				return "", err
			}
			if rooms == nil {
				return "", unknown
			}
			if slices.ContainsFunc(rooms, func(ch channel) bool { return ch.Name == name }) {
				return "", errors.New("ce nom de salon est indisponible. Pour rattacher un salon existant, sélectionnez-le")
			}
		}
	} else if err = a.require(ch, manageRoles); err != nil {
		return "", err
	}

	var item Interest
	if r.Interest != "" {
		if a.permissions(a.bot, nil)&manageRoles == 0 {
			return "", denied
		}
		item, err = c.ensureRole(ctx, &j, a, ch, r.Interest)
		if err != nil {
			return "", err
		}
		// Re-read both principals and the target after any role creation.
		a, err = c.authority(ctx, user)
		if err != nil {
			return "", err
		}
		if err = a.accessRole(item.RoleID); err != nil {
			return "", err
		}
	}
	if r.Operation == "creer" {
		if err = a.require(nil, manageChannels); err != nil {
			return "", err
		}
		verified, err := c.create(ctx, &j, a, name, r.Interest, item.RoleID)
		if err != nil {
			return "", err
		}
		ch = &verified
		delete(j.Creating, name)
	} else {
		if err = c.attach(ctx, user, ch.ID, item.RoleID); err != nil {
			return "", err
		}
		verified, err := c.readChannel(ctx, ch.ID)
		if err != nil {
			return "", unknown
		}
		ch = &verified
	}
	if item.RoleID != "" {
		if !interestVisible(*ch, a.guild, item.RoleID) {
			return "", unknown
		}
		for i := range j.Added {
			if j.Added[i].Key == item.Key && j.Added[i].ChannelID == "" {
				j.Added[i].ChannelID = ch.ID
			}
		}
	}
	if err = c.Catalog.save(j); err != nil {
		return "", err
	}
	if item.RoleID != "" {
		return fmt.Sprintf("Salon #%s vérifié sur Discord. Le choix « %s » dans /salons donne accès à ce salon.", ch.Name, item.Label), nil
	}
	return "Salon vérifié sur Discord, #" + ch.Name + ".", nil
}

// Persist the reservation and the returned ID separately. A readback failure
// can be retried after a restart without issuing a second create request.
func (c Client) create(ctx context.Context, j *journal, a authority, name, label, roleID string) (channel, error) {
	var ch channel
	pending, exists := j.Creating[name]
	if roleID != "" {
		if err := a.require(nil, manageRoles|view); err != nil {
			return ch, err
		}
	}
	if !exists {
		payload := map[string]any{"type": 0, "name": name}
		if roleID != "" {
			payload["permission_overwrites"] = []overwrite{{ID: a.guild, Deny: view}, {ID: roleID, Allow: view}, {ID: c.BotID, Type: 1, Allow: view}}
		}
		pending.Interest = label
		pending.Receipt = "eris-channel-" + rand.Text()
		j.Creating[name] = pending
		if err := c.Catalog.save(*j); err != nil {
			return ch, err
		}
		if err := c.discordRequest(ctx, "POST", "/guilds/"+a.guild+"/channels", payload, &ch, pending.Receipt); err != nil {
			if rejected(err) {
				delete(j.Creating, name)
				if saveErr := c.Catalog.save(*j); saveErr != nil {
					return ch, saveErr
				}
			}
			return ch, err
		}
		if !ID(ch.ID) {
			return ch, unknown
		}
		pending.ID = ch.ID
		j.Creating[name] = pending
		if err := c.Catalog.save(*j); err != nil {
			return ch, err
		}
	}
	if pending.ID == "" {
		id, err := c.recoverPost(ctx, a, 10, pending.Receipt)
		if err != nil {
			return ch, err
		}
		pending.ID = id
	}
	ch, err := c.readChannel(ctx, pending.ID)
	if err != nil || ch.Name != name {
		return ch, unknown
	}
	return ch, nil
}

func (c Client) ensureRole(ctx context.Context, j *journal, a authority, ch *channel, label string) (Interest, error) {
	item, err := c.Catalog.lookup(*j, label)
	if err != nil {
		return item, err
	}
	if item.Key != "" {
		if item.RoleID == "" {
			if err = a.require(nil, manageRoles); err != nil {
				return item, err
			}
			id, err := c.recoverPost(ctx, a, 30, j.RolePosts[item.Key])
			if err != nil {
				return item, err
			}
			if err = a.accessRole(id); err != nil {
				return item, err
			}
			item.RoleID = id
			for i := range j.Added {
				if j.Added[i].Key == item.Key {
					j.Added[i] = item
				}
			}
			delete(j.RolePosts, item.Key)
			if err = c.Catalog.save(*j); err != nil {
				return item, err
			}
		}
		return item, a.accessRole(item.RoleID)
	}
	if len(j.Added)+len(c.Catalog.Seed) >= 25 {
		return item, errors.New("les 25 places du sélecteur sont occupées")
	}
	if err = a.require(nil, manageRoles); err != nil {
		return item, err
	}
	// New guild roles are placed at the bottom. Neither principal may act using only @everyone.
	for _, m := range []member{a.caller, a.bot} {
		if m.User.ID != a.owner && !slices.ContainsFunc(m.Roles, func(id string) bool { return *a.roles[id].Position > 0 }) {
			return item, denied
		}
	}
	if ch != nil {
		if err = a.require(ch, manageRoles); err != nil {
			return item, err
		}
	}
	// Never adopt an existing role merely because its display name matches.
	key := fmt.Sprintf("di-%x", sha256.Sum256([]byte(strings.ToLower(label))))[:19]
	if other, e := c.Catalog.lookup(*j, key); e != nil || other.Key != "" {
		return item, errors.New("clé de centre déjà utilisée")
	}
	item = Interest{Key: key, Label: label}
	j.Added = append(j.Added, item)
	receipt := "eris-role-" + rand.Text()
	j.RolePosts[key] = receipt
	if err = c.Catalog.save(*j); err != nil {
		return item, err
	}
	var created role
	if err = c.discordRequest(ctx, "POST", "/guilds/"+a.guild+"/roles", map[string]any{"name": label, "permissions": "0", "mentionable": false, "hoist": false}, &created, receipt); err != nil {
		if rejected(err) {
			delete(j.RolePosts, key)
			j.Added = j.Added[:len(j.Added)-1]
			if e := c.Catalog.save(*j); e != nil {
				return item, e
			}
		}
		return item, err
	}
	if !ID(created.ID) || created.ID == a.guild || a.roles[created.ID].ID != "" || created.Managed == nil || *created.Managed || created.Permissions != "0" {
		return item, unknown
	}
	delete(j.RolePosts, key)
	item.RoleID = created.ID
	j.Added[len(j.Added)-1] = item
	return item, c.Catalog.save(*j)
}

func getOverwrite(ch channel, id string, kind int) overwrite {
	for _, w := range ch.Overwrites {
		if w.ID == id && w.Type == kind {
			return w
		}
	}
	return overwrite{ID: id, Type: kind}
}

func interestVisible(ch channel, guild, roleID string) bool {
	everyone := getOverwrite(ch, guild, 0)
	choice := getOverwrite(ch, roleID, 0)
	return everyone.Deny&view != 0 && everyone.Allow&view == 0 && choice.Allow&view != 0 && choice.Deny&view == 0
}

func (c Client) attach(ctx context.Context, user, id, roleID string) error {
	// Limit each PUT to one overwrite, preserving all bits except VIEW_CHANNEL.
	// Keep the bot's existing access before hiding the channel from @everyone.
	for _, target := range []struct {
		id   string
		kind int
	}{{roleID, 0}, {c.BotID, 1}, {c.Catalog.Guild, 0}} {
		a, err := c.authority(ctx, user)
		if err != nil {
			return err
		}
		ch, err := c.readChannel(ctx, id)
		if err != nil {
			return err
		}
		if err = a.require(&ch, manageRoles); err != nil {
			return err
		}
		if err = a.accessRole(roleID); err != nil {
			return err
		}
		// Opening an existing channel must not activate a staff overwrite for a self-service role.
		const staffPermissions = admin | manageChannels | manageRoles | 1<<13 | 1<<29 | 1<<33 | 1<<34
		if getOverwrite(ch, roleID, 0).Allow&staffPermissions != 0 {
			return denied
		}
		if target.id == c.BotID {
			hypothetical := ch
			hypothetical.Overwrites = slices.Clone(ch.Overwrites)
			e := getOverwrite(ch, a.guild, 0)
			hypothetical.Overwrites = slices.DeleteFunc(hypothetical.Overwrites, func(w overwrite) bool { return w.ID == e.ID })
			e.Deny |= view
			e.Allow &^= view
			hypothetical.Overwrites = append(hypothetical.Overwrites, e)
			if a.permissions(a.bot, &hypothetical)&view != 0 {
				continue
			}
		}
		w := getOverwrite(ch, target.id, target.kind)
		before := w
		if target.id == a.guild {
			w.Deny |= view
			w.Allow &^= view
		} else {
			w.Allow |= view
			w.Deny &^= view
		}
		if w != before {
			endpoint := "/channels/" + id + "/permissions/" + w.ID
			w.ID = ""
			if err = c.request(ctx, "PUT", endpoint, w, nil); err != nil {
				return err
			}
		}
	}
	return nil
}
