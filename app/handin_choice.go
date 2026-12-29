package main

// What the user decided about sending work. Kept in its own file and changed only by the user's own
// buttons, so neither the project rules, the project list nor a settings patch can answer for them.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type handInYes struct {
	Repo string    `json:"repo"` // the project it was given for: a yes does not follow a moved target
	User string    `json:"user"` // the GitHub account it was given with
	At   time.Time `json:"at"`
}

type handInChoices struct {
	Yes   map[string]handInYes `json:"yes"`
	Later map[string]time.Time `json:"later"` // "keep it here for now"
}

var choiceMu sync.Mutex

func choicePath() string { return filepath.Join(dataDir, "handin.json") }

func readChoices() handInChoices {
	var c handInChoices
	if b, err := os.ReadFile(choicePath()); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if c.Yes == nil {
		c.Yes = map[string]handInYes{}
	}
	if c.Later == nil {
		c.Later = map[string]time.Time{}
	}
	return c
}

func loadChoices() handInChoices {
	choiceMu.Lock()
	defer choiceMu.Unlock()
	return readChoices()
}

func changeChoices(f func(*handInChoices)) error {
	choiceMu.Lock()
	defer choiceMu.Unlock()
	c := readChoices()
	f(&c)
	b, _ := json.MarshalIndent(c, "", " ")
	return writeFileAtomic(choicePath(), b)
}

// saidYes: the user agreed to send this project's work, to this repository, from the signed-in account.
func (c handInChoices) saidYes(p Project, user string) bool {
	y, ok := c.Yes[p.ID]
	return ok && user != "" && strings.EqualFold(y.Repo, p.Repo) && strings.EqualFold(y.User, user)
}

// approveHandIn records a yes. repo and user are what the user saw on the button.
func approveHandIn(id, repo, user string) error {
	p, ok := projectByID(id)
	if !ok {
		return errors.New("DecompQuest no longer knows that game. Reload the page and try again. Nothing was sent.")
	}
	if disableHandIn {
		return errors.New("This version of DecompQuest keeps all work on this computer. Nothing was sent.")
	}
	if !policyFor(p).agreed() {
		return fmt.Errorf("The team rebuilding %s has not agreed to receive DecompQuest work yet, so it stays on this computer.", p.Game)
	}
	c := getConfig()
	if c.GitHubToken == "" || c.GitHubUser == "" {
		return errors.New("Sign in to GitHub first, then choose Send again. Nothing was sent.")
	}
	if !strings.EqualFold(repo, p.Repo) || !strings.EqualFold(user, c.GitHubUser) {
		return errors.New("The project or the GitHub account changed while this page was open. Reload it, check both and choose again. Nothing was sent.")
	}
	return changeChoices(func(c *handInChoices) {
		c.Yes[p.ID] = handInYes{Repo: p.Repo, User: user, At: time.Now()}
		delete(c.Later, p.ID)
	})
}

func keepHandInHere(id string) error {
	return changeChoices(func(c *handInChoices) {
		delete(c.Yes, id)
		c.Later[id] = time.Now()
	})
}
